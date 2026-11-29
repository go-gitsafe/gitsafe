package main

// The budget preflight: refuse to MERGE when the REST budget cannot cover the
// whole job that follows.
//
// 2026-11-27/28, go-tex/engine #956, #957, #958: each merged, then stopped in the
// main-CI watch ("the REST budget is down to 976 (margin 1000)") and left a
// merged, untagged commit on main until the quota reset. The budget was already
// near the margin BEFORE the merge; nothing asked. A merge cannot be undone and
// the watch cannot be resumed from outside, so the question is asked first.
//
// Source, opened before this was written: GitHub REST, "Get rate limit status
// for the authenticated user", GET /rate_limit,
// https://docs.github.com/en/rest/rate-limit/rate-limit. It says "Accessing this
// endpoint does not count against your REST API rate limit"; `resources.core` is
// the status "for all non-search-related resources in the REST API" and
// `resources.graphql` "for the GraphQL API"; each carries limit, used,
// remaining and reset, which the page types only as "integer" (it does not name
// the unit; the live API returns UTC epoch seconds, and the test pins that
// reading). Because the call is free, asking costs nothing against the very
// budget being measured.
//
// Cost model, per call to GitHub's REST API (one request = one unit):
//
//	need = margin                              what Renovate keeps (defaultMargin)
//	     + mergeCalls                          ghmerge: PR, checks, merge, cleanup
//	     + polls(waitMain) x 1                 one workflow-run listing per poll
//	     + tagReleaseCalls                     post-merge reads, tag, release
//	     + backfillMax                         older releases, when backfill is on
//
// polls(wait) replays maincheck.go's schedule (first poll at once, then
// pollFirst growing by half to pollCeiling) and is an upper bound: the watch
// usually ends early. -wait-main 0 costs 0 polls. GraphQL is read only for the
// backfill (one query) and is held to the same margin the budget type applies.
//
// When /rate_limit cannot be read the run PROCEEDS, LOUDLY: refusing on an
// unreadable status would block every release for a transient failure of an
// endpoint that is not on the merge's critical path, and the in-watch guard
// (budget.low, from the X-RateLimit-Remaining headers) still stops a run that
// really is short. What it must never do is pass off "unread" as "fine", so the
// line says it was NOT checked.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	mergeCalls      = 25 // ghmerge's own reads and writes: an estimate, deliberately generous
	tagReleaseCalls = 10 // after the merge: merge state, merge commit, tag, release
	backfillGraphQL = 2  // one state query, with room
)

// restPolls is how many workflow-run listings a watch of length wait can make:
// an upper bound, replaying the schedule of waitMainCI.
//
// The loop is bounded on its own: no watch polls more than once a second, so
// limit polls cover any schedule, and an interval is never under a second. A
// schedule that stopped advancing (a zero interval, a comparison that never
// holds) then ends at the cap instead of hanging the release; mutsweep found
// exactly that hang in the unbounded form.
func restPolls(wait time.Duration) int {
	if wait <= 0 {
		return 0
	}
	limit := int(wait/time.Second) + 2
	polls, elapsed, interval := 1, time.Duration(0), max(pollFirst, time.Second)
	for polls < limit {
		elapsed += min(interval, wait-elapsed)
		polls++
		if elapsed >= wait {
			return polls
		}
		interval = max(min(interval*3/2, pollCeiling), time.Second)
	}
	return limit
}

// restNeed is the REST calls the job may spend after the preflight, and the
// parts of the sum for the message.
func restNeed(margin int, wait time.Duration, backfill int) (int, string) {
	polls := restPolls(wait)
	total := margin + mergeCalls + polls + tagReleaseCalls + backfill
	parts := fmt.Sprintf("margin %d + merge %d + %d poll(s) of main CI over %s + tag/release %d", margin, mergeCalls, polls, wait, tagReleaseCalls)
	if backfill > 0 {
		parts += fmt.Sprintf(" + backfill %d", backfill)
	}
	return total, parts
}

// rateStatus is what /rate_limit says; a negative remaining is "not reported".
type rateStatus struct {
	core, graphql int
	coreReset     int64 // epoch seconds
	graphqlReset  int64
}

// readRateLimit asks GET /rate_limit, which is not counted against the limit.
func readRateLimit(token string) (rateStatus, error) {
	resp, err := api(token, http.MethodGet, apiBase+"/rate_limit", nil)
	if err != nil {
		return rateStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return rateStatus{}, fmt.Errorf("GET /rate_limit answered %d", resp.StatusCode)
	}
	var out struct {
		Resources struct {
			Core    *struct{ Remaining, Reset int64 } `json:"core"`
			GraphQL *struct{ Remaining, Reset int64 } `json:"graphql"`
		} `json:"resources"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return rateStatus{}, fmt.Errorf("reading /rate_limit: %w", err)
	}
	if out.Resources.Core == nil {
		return rateStatus{}, fmt.Errorf("/rate_limit has no resources.core")
	}
	st := rateStatus{core: int(out.Resources.Core.Remaining), coreReset: out.Resources.Core.Reset, graphql: -1}
	if g := out.Resources.GraphQL; g != nil {
		st.graphql, st.graphqlReset = int(g.Remaining), g.Reset
	}
	return st, nil
}

// at renders a reset (epoch seconds) in local time, with how long away it is.
func at(reset int64) string {
	t := time.Unix(reset, 0)
	return fmt.Sprintf("%s (in %s)", t.Local().Format("2006-01-02 15:04 MST"), t.Sub(now()).Round(time.Minute))
}

// budgetPreflight judges whether a FRESH merge may start. It returns the lines
// to print on stdout (a verdict) and stderr (a refusal or a warning), and
// refuse = true when nothing must be merged.
func budgetPreflight(token, repo string, number int, wait time.Duration, noBackfill bool, backfillMax int) (out, errs string, refuse bool) {
	backfill := 0
	if !noBackfill && backfillMax > 0 {
		backfill = backfillMax
	}
	need, parts := restNeed(defaultMargin, wait, backfill)
	st, err := readRateLimit(token)
	if err != nil {
		return "", fmt.Sprintf("ghrelease: WARNING: the REST budget was NOT checked (%v); proceeding, the guard inside the main-CI watch still applies. "+
			"The whole job needs about %d REST calls.\n", err, need), false
	}
	if st.core < need {
		return "", fmt.Sprintf("ghrelease: NOT merging %s#%d: the REST budget cannot cover the whole job (merge, watch main CI, tag, release).\n"+
			"ghrelease: remaining %d, needed %d (%s); it resets %s.\n"+
			"ghrelease: NOTHING was merged; re-run the same command after the reset.\n", repo, number, st.core, need, parts, at(st.coreReset)), true
	}
	if backfill > 0 && st.graphql >= 0 && st.graphql < defaultMargin+backfillGraphQL {
		return "", fmt.Sprintf("ghrelease: NOT merging %s#%d: the GraphQL budget cannot cover the release backfill: remaining %d, needed %d; it resets %s.\n"+
			"ghrelease: NOTHING was merged; re-run after the reset, or pass -no-backfill.\n", repo, number, st.graphql, defaultMargin+backfillGraphQL, at(st.graphqlReset)), true
	}
	return fmt.Sprintf("REST budget %d covers the %d needed for the whole job (%s)\n", st.core, need, parts), "", false
}
