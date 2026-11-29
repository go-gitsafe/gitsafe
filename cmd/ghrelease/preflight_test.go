package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// budgetGH is a GitHub with one pull request, o/r#3, that is open until the
// fake merge runs, and a /rate_limit that says what the test wants.
type budgetGH struct {
	mu          sync.Mutex
	merged      bool
	rateCode    int
	core        int
	graphql     int
	reset       int64
	rateReads   int
	mergeRuns   int
	tagged      int
	released    int
	pollsServed int
}

func (g *budgetGH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("X-RateLimit-Remaining", "4000")
	switch r.Method + " " + r.URL.Path {
	case "GET /rate_limit":
		g.rateReads++
		if g.rateCode != 0 {
			w.WriteHeader(g.rateCode)
			fmt.Fprint(w, `{}`)
			return
		}
		fmt.Fprintf(w, `{"resources":{"core":{"limit":5000,"remaining":%d,"reset":%d},"graphql":{"limit":5000,"remaining":%d,"reset":%d}}}`,
			g.core, g.reset, g.graphql, g.reset)
	case "GET /repos/o/r/git/matching-refs/tags/v":
		fmt.Fprint(w, `[]`)
	case "GET /repos/o/r/git/ref/tags/v1.0.0":
		http.NotFound(w, r)
	case "GET /repos/o/r/pulls/3":
		if g.merged {
			fmt.Fprintf(w, `{"merged":true,"merge_commit_sha":%q,"base":{"ref":"main"}}`, mergeSHA)
		} else {
			fmt.Fprint(w, `{"merged":false,"base":{"ref":"main"}}`)
		}
	case "GET /repos/o/r/actions/runs":
		g.pollsServed++
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[%s]}`, run1("ci", "completed", "success"))
	case "POST /repos/o/r/git/refs":
		g.tagged++
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
	case "POST /repos/o/r/releases":
		g.released++
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

// budgetRun runs `ghrelease [args] o/r 3 v1.0.0` against g.
func budgetRun(t *testing.T, g *budgetGH, args ...string) (code int, out, errs string) {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	clk := &fakeClock{t: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	oh, om, osl, on := httpDo, runMerge, sleep, now
	t.Cleanup(func() { httpDo, runMerge, sleep, now = oh, om, osl, on })
	httpDo = func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultClient.Do(req)
	}
	runMerge = func(string, int, []string, io.Writer, io.Writer) error {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.mergeRuns++
		g.merged = true
		return nil
	}
	sleep, now = clk.sleep, clk.now
	var o, e bytes.Buffer
	full := append([]string{"-token-file", withToken(t, "t"), "-no-backfill"}, args...)
	full = append(full, "o/r", "3", "v1.0.0")
	code = run(full, &o, &e)
	return code, o.String(), e.String()
}

func TestRestPollsReplaysTheWatchSchedule(t *testing.T) {
	if got := restPolls(0); got != 0 {
		t.Errorf("wait 0: %d polls, want 0", got)
	}
	short, long := restPolls(time.Minute), restPolls(30*time.Minute)
	if short < 2 || long <= short {
		t.Errorf("polls: 1m = %d, 30m = %d", short, long)
	}
	// 30 minutes is within [30, 60] polls: 1/min at the ceiling after ~3 minutes.
	if long < 28 || long > 60 {
		t.Errorf("30m = %d polls, out of the plausible range", long)
	}
	// Bounded: never more than one poll a second, whatever the wait.
	for _, w := range []time.Duration{time.Nanosecond, time.Second, 3 * time.Second, 24 * time.Hour} {
		if got, limit := restPolls(w), int(w/time.Second)+2; got < 2 || got > limit {
			t.Errorf("wait %s: %d polls, want within [2, %d]", w, got, limit)
		}
	}
}

func TestAFreshMergeIsRefusedWhenTheBudgetCannotCoverTheJob(t *testing.T) {
	reset := time.Date(2026, 11, 1, 12, 41, 0, 0, time.UTC).Unix()
	g := &budgetGH{core: 976, graphql: 5000, reset: reset}
	code, out, errs := budgetRun(t, g)
	if code != 1 || g.mergeRuns != 0 || g.tagged != 0 {
		t.Fatalf("exit %d, merges %d, tags %d\nout: %s\nerr: %s", code, g.mergeRuns, g.tagged, out, errs)
	}
	need, _ := restNeed(defaultMargin, defaultWaitMain, 0)
	for _, want := range []string{"NOTHING was merged", "remaining 976", fmt.Sprintf("needed %d", need),
		time.Unix(reset, 0).Local().Format("2006-01-02 15:04 MST"), "re-run"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q: %s", want, errs)
		}
	}
}

func TestAFreshMergeGoesAheadWhenTheBudgetCoversTheJob(t *testing.T) {
	need, _ := restNeed(defaultMargin, defaultWaitMain, 0)
	g := &budgetGH{core: need, graphql: 5000, reset: 1}
	code, out, errs := budgetRun(t, g)
	if code != 0 || g.mergeRuns != 1 || g.tagged != 1 || g.released != 1 {
		t.Fatalf("exit %d, merges %d, tags %d, releases %d\nerr: %s", code, g.mergeRuns, g.tagged, g.released, errs)
	}
	if !strings.Contains(out, "covers the") {
		t.Errorf("stdout lacks the verdict: %s", out)
	}
	// One short of the need is refused: the bound is exact.
	g2 := &budgetGH{core: need - 1, graphql: 5000, reset: 1}
	if code, _, _ := budgetRun(t, g2); code != 1 || g2.mergeRuns != 0 {
		t.Errorf("need-1: exit %d, merges %d", code, g2.mergeRuns)
	}
}

func TestAnAlreadyMergedRequestIgnoresALowPreflight(t *testing.T) {
	g := &budgetGH{merged: true, core: 5, graphql: 5, reset: 1}
	code, out, errs := budgetRun(t, g)
	if code != 0 || g.mergeRuns != 0 || g.tagged != 1 || g.released != 1 {
		t.Fatalf("exit %d, merges %d, tags %d, releases %d\nout: %s\nerr: %s", code, g.mergeRuns, g.tagged, g.released, out, errs)
	}
	if g.rateReads != 0 {
		t.Errorf("the resume read /rate_limit %d time(s)", g.rateReads)
	}
}

func TestAnUnreadableRateLimitProceedsAndSaysItWasNotChecked(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusInternalServerError} {
		g := &budgetGH{rateCode: code}
		got, out, errs := budgetRun(t, g)
		if got != 0 || g.mergeRuns != 1 || g.tagged != 1 {
			t.Fatalf("answer %d: exit %d, merges %d, tags %d: %s", code, got, g.mergeRuns, g.tagged, errs)
		}
		if !strings.Contains(errs, "NOT checked") || strings.Contains(out, "covers the") {
			t.Errorf("answer %d: unread passed off or silent\nout: %s\nerr: %s", code, out, errs)
		}
	}
}

func TestWaitMainZeroCostsNoPolls(t *testing.T) {
	need0, _ := restNeed(defaultMargin, 0, 0)
	needFull, _ := restNeed(defaultMargin, defaultWaitMain, 0)
	if need0 >= needFull {
		t.Fatalf("need with -wait-main 0 = %d, with 30m = %d", need0, needFull)
	}
	// Enough for no watch, not for the 30 minutes one.
	g := &budgetGH{core: need0, graphql: 5000, reset: 1}
	if code, _, errs := budgetRun(t, g, "-wait-main", "0"); code != 0 || g.mergeRuns != 1 {
		t.Fatalf("-wait-main 0: exit %d, merges %d: %s", code, g.mergeRuns, errs)
	}
	g2 := &budgetGH{core: need0, graphql: 5000, reset: 1}
	if code, _, _ := budgetRun(t, g2); code != 1 || g2.mergeRuns != 0 {
		t.Errorf("default wait with the budget of no wait: exit %d, merges %d", code, g2.mergeRuns)
	}
}

func TestTheDryRunPrintsTheSameVerdict(t *testing.T) {
	g := &budgetGH{core: 10, graphql: 5000, reset: time.Date(2026, 11, 1, 13, 0, 0, 0, time.UTC).Unix()}
	code, _, errs := budgetRun(t, g, "-dry-run")
	if code != 1 || g.mergeRuns != 0 || !strings.Contains(errs, "NOTHING was merged") {
		t.Fatalf("low: exit %d, merges %d: %s", code, g.mergeRuns, errs)
	}
	g2 := &budgetGH{core: 5000, graphql: 5000, reset: 1}
	code, out, errs := budgetRun(t, g2, "-dry-run")
	if code != 0 || g2.mergeRuns != 0 || !strings.Contains(out, "covers the") {
		t.Fatalf("ample: exit %d, merges %d\nout: %s\nerr: %s", code, g2.mergeRuns, out, errs)
	}
	g3 := &budgetGH{rateCode: http.StatusBadGateway}
	code, _, errs = budgetRun(t, g3, "-dry-run")
	if code != 0 || !strings.Contains(errs, "NOT checked") {
		t.Errorf("unread: exit %d: %s", code, errs)
	}
}

func TestTheGraphQLBudgetMattersOnlyWithTheBackfill(t *testing.T) {
	g := &budgetGH{core: 5000, graphql: 3, reset: 1}
	if code, _, errs := budgetRun(t, g, "-no-backfill"); code != 0 || g.mergeRuns != 1 {
		t.Fatalf("-no-backfill: exit %d, merges %d: %s", code, g.mergeRuns, errs)
	}
	// budgetRun already passes -no-backfill; call the judge directly for the other polarity.
	judge := func(graphql int) (string, bool) {
		srv := httptest.NewServer(&budgetGH{core: 5000, graphql: graphql, reset: 1})
		defer srv.Close()
		target, _ := url.Parse(srv.URL)
		oh := httpDo
		defer func() { httpDo = oh }()
		httpDo = func(req *http.Request) (*http.Response, error) {
			req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
			return http.DefaultClient.Do(req)
		}
		_, errs, refuse := budgetPreflight("t", "o/r", 3, 0, false, 5)
		return errs, refuse
	}
	needGQ := defaultMargin + backfillGraphQL
	for _, c := range []struct {
		remaining int
		refuse    bool
	}{{0, true}, {3, true}, {needGQ - 1, true}, {needGQ, false}} {
		errs, refuse := judge(c.remaining)
		if refuse != c.refuse || (refuse && !strings.Contains(errs, "GraphQL")) {
			t.Errorf("backfill on, graphql %d: refuse=%v (want %v) %q", c.remaining, refuse, c.refuse, errs)
		}
	}
}

func TestReadRateLimitRefusesEveryAnswerItCannotTrust(t *testing.T) {
	valid := `{"resources":{"core":{"remaining":42,"reset":7},"graphql":{"remaining":9,"reset":8}}}`
	for _, c := range []struct {
		name string
		code int
		body string
		doEr error
		ok   bool
	}{
		{"valid", 200, valid, nil, true},
		{"error status with a valid-looking body", 500, valid, nil, false},
		{"200 without core", 200, `{"resources":{}}`, nil, false},
		{"200 that is not JSON", 200, `<html>`, nil, false},
		// encoding/json fills core and THEN reports the wrong type: only the
		// decode error says this answer cannot be trusted.
		{"200 with core read but a field of the wrong type", 200,
			`{"resources":{"core":{"remaining":42,"reset":7},"graphql":{"remaining":"many"}}}`, nil, false},
		{"transport error", 0, "", io.ErrUnexpectedEOF, false},
	} {
		oh := httpDo
		httpDo = func(*http.Request) (*http.Response, error) {
			if c.doEr != nil {
				return nil, c.doEr
			}
			return reply(c.code, c.body), nil
		}
		st, err := readRateLimit("t")
		httpDo = oh
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
		if c.ok && (st.core != 42 || st.coreReset != 7 || st.graphql != 9 || st.graphqlReset != 8) {
			t.Errorf("%s: read %+v", c.name, st)
		}
	}
}
