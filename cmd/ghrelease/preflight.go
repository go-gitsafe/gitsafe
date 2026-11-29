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
//	     + fleet                               what EVERYONE ELSE spends meanwhile
//
// polls(wait) replays maincheck.go's schedule (nextPoll, shared with the watch)
// and is an upper bound: the watch usually ends early. -wait-main 0 costs 0
// polls.
//
// fleet: the quota is per user and ~25 sessions plus Renovate spend from it.
// Counting only this run's own calls passed at ~1070 remaining, and the rest of
// the fleet then needed only ~70 calls during a 30-minute watch to recreate the
// #956 state exactly (both reviews of #194 found this). So the job also needs
// what the others will spend before it ends: the window's rate so far (used /
// time since the window opened, at least minElapsed so an early burst is not
// read as a rate) times the part of the job (wait + one minute for the merge)
// that falls before the reset, after which the quota refills. It is an
// estimate, and the in-watch guard stays the backstop.
//
// The release backfill is NOT part of it: it runs after the release, and its
// failure does not change the exit status, so a short budget there cannot strand
// a merge, and refusing the merge for it would only lose a release.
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

	rateWindow = time.Hour        // GitHub's primary REST limit is per hour; reset ends the window
	minElapsed = 10 * time.Minute // early in a window, a burst is not a rate
	mergeTime  = time.Minute      // the job's length besides the watch
	maxUsed    = 1 << 20          // bound on an untrusted "used", far above any real limit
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
		interval = max(nextPoll(interval), time.Second)
	}
	return limit
}

// restNeed is the REST calls THIS job may spend after the preflight, margin
// included, and the parts of the sum for the message.
func restNeed(margin int, wait time.Duration) (int64, string) {
	polls := restPolls(wait)
	total := int64(margin + mergeCalls + polls + tagReleaseCalls)
	parts := fmt.Sprintf("margin %d + merge %d + %d poll(s) of main CI over %s + tag/release %d", margin, mergeCalls, polls, wait, tagReleaseCalls)
	return total, parts
}

// fleetSpend estimates what the rest of the fleet spends from the shared quota
// during a job of length job: the window's rate so far, over the part of the job
// before the reset. 0 when the reset is already past (the quota refills first).
func fleetSpend(used, reset int64, job time.Duration) int64 {
	until := time.Unix(reset, 0).Sub(now())
	if until <= 0 || job <= 0 || used <= 0 {
		return 0
	}
	used = min(used, maxUsed)
	horizon := min(job, until)
	elapsed := max(rateWindow-until, minElapsed)
	// used <= 2^20 and horizon <= 1h (3.6e12 ns): the product stays under 2^63.
	return (used*int64(horizon) + int64(elapsed) - 1) / int64(elapsed)
}

// rateStatus is what /rate_limit says about the core (REST) resource.
type rateStatus struct {
	remaining, used int64
	reset           int64 // epoch seconds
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
	// Pointers: a field that is absent must read as "not reported", never as a
	// real 0 (a refusal with "remaining 0" and a reset in 1970 would be false).
	var out struct {
		Resources struct {
			Core *struct{ Remaining, Used, Reset *int64 } `json:"core"`
		} `json:"resources"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return rateStatus{}, fmt.Errorf("reading /rate_limit: %w", err)
	}
	c := out.Resources.Core
	if c == nil || c.Remaining == nil || c.Used == nil || c.Reset == nil {
		return rateStatus{}, fmt.Errorf("/rate_limit lacks resources.core remaining, used or reset")
	}
	if *c.Remaining < 0 || *c.Used < 0 || *c.Reset <= 0 {
		return rateStatus{}, fmt.Errorf("/rate_limit reports remaining %d, used %d, reset %d", *c.Remaining, *c.Used, *c.Reset)
	}
	return rateStatus{remaining: *c.Remaining, used: *c.Used, reset: *c.Reset}, nil
}

// at renders a reset (epoch seconds) in local time, with how long away it is.
func at(reset int64) string {
	t := time.Unix(reset, 0)
	return fmt.Sprintf("%s (in %s)", t.Local().Format("2006-01-02 15:04 MST"), t.Sub(now()).Round(time.Minute))
}

// budgetPreflight judges whether a FRESH merge may start. It returns the lines
// to print on stdout (a verdict) and stderr (a refusal or a warning), and
// refuse = true when nothing must be merged.
func budgetPreflight(token, repo string, number int, wait time.Duration) (out, errs string, refuse bool) {
	own, parts := restNeed(defaultMargin, wait)
	st, err := readRateLimit(token)
	if err != nil {
		return "", fmt.Sprintf("ghrelease: WARNING: the REST budget was NOT checked (%v); proceeding, the guard inside the main-CI watch still applies. "+
			"This job alone needs about %d REST calls.\n", err, own), false
	}
	fleet := fleetSpend(st.used, st.reset, wait+mergeTime)
	need := own + fleet
	if st.remaining < need {
		return "", fmt.Sprintf("ghrelease: NOT merging %s#%d: the REST budget would likely fall under the margin before the job ends (merge, watch main CI, tag, release).\n"+
			"ghrelease: remaining %d, needed %d (%s + about %d spent by the rest of the fleet meanwhile, at this window's rate: %d used so far); it resets %s.\n"+
			"ghrelease: this run merged nothing; re-run the same command after the reset.\n",
			repo, number, st.remaining, need, parts, fleet, st.used, at(st.reset)), true
	}
	return fmt.Sprintf("REST budget %d covers the %d needed (%s + about %d for the rest of the fleet before the reset)\n", st.remaining, need, parts, fleet), "", false
}
