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
	prCode      int // non-zero: GET pulls/3 answers this, so the merge state is unread
	core        int64
	used        int64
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
		fmt.Fprintf(w, `{"resources":{"core":{"limit":5000,"remaining":%d,"used":%d,"reset":%d},"graphql":{"limit":5000,"remaining":5000,"used":0,"reset":%d}}}`,
			g.core, g.used, g.reset, g.reset)
	case "GET /repos/o/r/git/matching-refs/tags/v":
		fmt.Fprint(w, `[]`)
	case "GET /repos/o/r/git/ref/tags/v1.0.0":
		http.NotFound(w, r)
	case "GET /repos/o/r/pulls/3":
		if g.prCode != 0 {
			w.WriteHeader(g.prCode)
			fmt.Fprint(w, `{}`)
			return
		}
		if g.merged {
			fmt.Fprintf(w, `{"merged":true,"merge_commit_sha":%q,"base":{"ref":"main"}}`, mergeSHA)
		} else {
			fmt.Fprint(w, `{"merged":false,"base":{"ref":"main"}}`)
		}
	case "GET /repos/o/r/commits/" + mergeSHA + "/pulls":
		fmt.Fprint(w, `[{"number":3}]`)
	case "GET /repos/o/r/commits/" + mergeSHA:
		fmt.Fprint(w, `{"commit":{"message":"x"}}`)
	case "GET /repos/o/r/actions/runs":
		g.pollsServed++
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[%s]}`, run1("ci", "completed", "success"))
	case "POST /repos/o/r/issues/3/comments":
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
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
	full := append([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "-no-backfill"}, args...)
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
	g := &budgetGH{core: 976, reset: reset}
	code, out, errs := budgetRun(t, g)
	if code != 1 || g.mergeRuns != 0 || g.tagged != 0 {
		t.Fatalf("exit %d, merges %d, tags %d\nout: %s\nerr: %s", code, g.mergeRuns, g.tagged, out, errs)
	}
	need, _ := restNeed(defaultMargin, defaultWaitMain)
	for _, want := range []string{"this run merged nothing", "remaining 976", fmt.Sprintf("needed %d", need),
		time.Unix(reset, 0).Local().Format("2006-01-02 15:04 MST"), "re-run"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q: %s", want, errs)
		}
	}
}

func TestAFreshMergeGoesAheadWhenTheBudgetCoversTheJob(t *testing.T) {
	need, _ := restNeed(defaultMargin, defaultWaitMain)
	g := &budgetGH{core: need, reset: 1}
	code, out, errs := budgetRun(t, g)
	if code != 0 || g.mergeRuns != 1 || g.tagged != 1 || g.released != 1 {
		t.Fatalf("exit %d, merges %d, tags %d, releases %d\nerr: %s", code, g.mergeRuns, g.tagged, g.released, errs)
	}
	if !strings.Contains(out, "covers the") {
		t.Errorf("stdout lacks the verdict: %s", out)
	}
	// One short of the need is refused: the bound is exact.
	g2 := &budgetGH{core: need - 1, reset: 1}
	if code, _, _ := budgetRun(t, g2); code != 1 || g2.mergeRuns != 0 {
		t.Errorf("need-1: exit %d, merges %d", code, g2.mergeRuns)
	}
}

// The rest of the fleet spends from the same quota during the watch. The #956
// failure: own need covered, the others spend ~80 calls, the watch stops at 976.
func TestTheFleetsSpendingDuringTheJobIsPartOfTheNeed(t *testing.T) {
	// Clock 12:00 (budgetRun); reset 12:30 → the window opened 11:30, 2000 used
	// in 30 minutes, and the whole 31-minute job but its last minute falls
	// before the reset: about 2000 more by the others.
	reset := time.Date(2026, 11, 1, 12, 30, 0, 0, time.UTC).Unix()
	own, _ := restNeed(defaultMargin, defaultWaitMain)
	g := &budgetGH{core: own + 2000, used: 2000, reset: reset}
	if code, out, errs := budgetRun(t, g); code != 0 || g.mergeRuns != 1 || !strings.Contains(out, "about 2000 for the rest of the fleet") {
		t.Fatalf("own+fleet: exit %d, merges %d\nout: %s\nerr: %s", code, g.mergeRuns, out, errs)
	}
	g2 := &budgetGH{core: own + 1999, used: 2000, reset: reset}
	code, _, errs := budgetRun(t, g2)
	if code != 1 || g2.mergeRuns != 0 || !strings.Contains(errs, "rest of the fleet") || !strings.Contains(errs, "2000 used so far") {
		t.Fatalf("own+fleet-1: exit %d, merges %d: %s", code, g2.mergeRuns, errs)
	}
}

func TestFleetSpendReadsTheWindowsRate(t *testing.T) {
	on := now
	t.Cleanup(func() { now = on })
	noon := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	now = func() time.Time { return noon }
	at := func(m int) int64 { return noon.Add(time.Duration(m) * time.Minute).Unix() }
	job := 31 * time.Minute
	for _, c := range []struct {
		name  string
		used  int64
		reset int64
		job   time.Duration
		want  int64
	}{
		{"mid-window: the job outlasts the reset", 2000, at(30), job, 2000},
		{"late: only 5 minutes before the refill", 2000, at(5), job, 182}, // ceil(2000*5/55)
		{"early: 2 minutes elapsed reads as 10", 2000, at(58), job, 6200}, // 2000*31/10
		{"reset already past: the quota refills first", 2000, at(-1), job, 0},
		{"nothing used", 0, at(30), job, 0},
		{"no job", 2000, at(30), 0, 0},
		{"an absurd used is bounded", 1 << 40, at(30), job, maxUsed},
	} {
		if got := fleetSpend(c.used, c.reset, c.job); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// The backfill runs after the release and cannot strand a merge: it must not
// refuse one, however low the budgets are for it.
func TestTheBackfillIsNotPartOfTheNeed(t *testing.T) {
	a, _ := restNeed(defaultMargin, defaultWaitMain)
	g := &budgetGH{core: a, reset: 1}
	srv := httptest.NewServer(g)
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	oh := httpDo
	t.Cleanup(func() { httpDo = oh })
	httpDo = func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultClient.Do(req)
	}
	if _, errs, refuse := budgetPreflight("t", "o/r", 3, defaultWaitMain); refuse {
		t.Errorf("refused at exactly this job's need: %s", errs)
	}
}

func TestAnAlreadyMergedRequestIgnoresALowPreflight(t *testing.T) {
	g := &budgetGH{merged: true, core: 5, reset: 1}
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
	need0, _ := restNeed(defaultMargin, 0)
	needFull, _ := restNeed(defaultMargin, defaultWaitMain)
	if need0 >= needFull {
		t.Fatalf("need with -wait-main 0 = %d, with 30m = %d", need0, needFull)
	}
	// Enough for no watch, not for the 30 minutes one.
	g := &budgetGH{core: need0, reset: 1}
	if code, _, errs := budgetRun(t, g, "-wait-main", "0"); code != 0 || g.mergeRuns != 1 {
		t.Fatalf("-wait-main 0: exit %d, merges %d: %s", code, g.mergeRuns, errs)
	}
	g2 := &budgetGH{core: need0, reset: 1}
	if code, _, _ := budgetRun(t, g2); code != 1 || g2.mergeRuns != 0 {
		t.Errorf("default wait with the budget of no wait: exit %d, merges %d", code, g2.mergeRuns)
	}
}

func TestTheDryRunPrintsTheSameVerdict(t *testing.T) {
	g := &budgetGH{core: 10, reset: time.Date(2026, 11, 1, 13, 0, 0, 0, time.UTC).Unix()}
	code, _, errs := budgetRun(t, g, "-dry-run")
	if code != 1 || g.mergeRuns != 0 || !strings.Contains(errs, "this run merged nothing") {
		t.Fatalf("low: exit %d, merges %d: %s", code, g.mergeRuns, errs)
	}
	// An unreadable merge state: the real run treats it as a fresh merge and
	// asks the budget, so the dry run must too.
	gu := &budgetGH{prCode: http.StatusInternalServerError, core: 10, reset: time.Date(2026, 11, 1, 13, 0, 0, 0, time.UTC).Unix()}
	code, _, errs = budgetRun(t, gu, "-dry-run")
	if code != 1 || gu.rateReads != 1 || !strings.Contains(errs, "this run merged nothing") {
		t.Fatalf("unread state, low: exit %d, rate reads %d: %s", code, gu.rateReads, errs)
	}
	g2 := &budgetGH{core: 5000, reset: 1}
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

func TestReadRateLimitRefusesEveryAnswerItCannotTrust(t *testing.T) {
	valid := `{"resources":{"core":{"remaining":42,"used":9,"reset":7}}}`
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
		// encoding/json fills every core field and THEN reports the wrong type
		// of a repeated key: only the decode error says this answer cannot be
		// trusted, every field after it looks complete.
		{"200 with core read but a field of the wrong type", 200,
			`{"resources":{"core":{"remaining":42,"used":9,"reset":7,"remaining":"many"}}}`, nil, false},
		// An absent field is "not reported", never a real 0.
		{"core without remaining", 200, `{"resources":{"core":{"used":9,"reset":7}}}`, nil, false},
		{"core without used", 200, `{"resources":{"core":{"remaining":42,"reset":7}}}`, nil, false},
		{"core without reset", 200, `{"resources":{"core":{"remaining":42,"used":9}}}`, nil, false},
		{"core that is empty", 200, `{"resources":{"core":{}}}`, nil, false},
		{"negative remaining", 200, `{"resources":{"core":{"remaining":-1,"used":9,"reset":7}}}`, nil, false},
		{"negative used", 200, `{"resources":{"core":{"remaining":42,"used":-1,"reset":7}}}`, nil, false},
		{"reset 0", 200, `{"resources":{"core":{"remaining":42,"used":9,"reset":0}}}`, nil, false},
		{"transport error", 0, "", io.ErrUnexpectedEOF, false},
	} {
		oh := httpDo
		t.Cleanup(func() { httpDo = oh })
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
		if c.ok && (st.remaining != 42 || st.used != 9 || st.reset != 7) {
			t.Errorf("%s: read %+v", c.name, st)
		}
	}
}
