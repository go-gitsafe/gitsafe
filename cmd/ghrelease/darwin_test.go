package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/darwingate"
)

const (
	linuxOK  = `{"name":"test (linux)","status":"completed","conclusion":"success","labels":["ubuntu-latest"]}`
	linuxRed = `{"name":"test (linux)","status":"completed","conclusion":"failure","runner_id":4,"steps":[{}],"labels":["ubuntu-latest"]}`
	skipped  = `{"name":"docs","status":"completed","conclusion":"skipped","labels":["ubuntu-latest"]}`
	macNever = `{"name":"test (macos)","status":"completed","conclusion":"cancelled","steps":[],"labels":["macos-latest"]}`
)

// macWait runs the wait over one failed run (id 7) holding jobs, after others.
type macWait struct {
	jobs   string // "": the listing is refused
	others []string
	v      darwingate.Verdict
	err    error
	polls  int // polls during which another run is still pending

	listed, judged, jobReads, reruns int
}

func (m *macWait) run(t *testing.T) (code int, out, errs string) {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/actions/runs":
			m.listed++
			runs := append([]string{run1("ci", "completed", "cancelled")}, m.others...)
			if m.listed <= m.polls {
				runs = append(runs, run1("slow", "in_progress", ""))
			}
			fmt.Fprintf(w, `{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ","))
		case "GET /repos/o/r/actions/runs/7/jobs":
			m.jobReads++
			if m.jobs == "" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"jobs":[%s]}`, m.jobs)
		case "POST /repos/o/r/actions/runs/7/rerun-failed-jobs":
			m.reruns++
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	oh, oj, osl, on := httpDo, judgeDarwin, sleep, now
	t.Cleanup(func() { httpDo, judgeDarwin, sleep, now = oh, oj, osl, on })
	httpDo = func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result(), nil
	}
	clk := &fakeClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}
	sleep, now = clk.sleep, clk.now
	judgeDarwin = func(_, repo, sha string) (darwingate.Verdict, error) {
		m.judged++
		if repo != "o/r" || sha != mergeSHA {
			t.Errorf("judged %s at %s", repo, sha)
		}
		return m.v, m.err
	}
	var o, e bytes.Buffer
	code = waitMainCI("t", "o/r", mergeSHA, "main", time.Hour, false, newBudget(0), nil, &o, &e)
	return code, o.String(), e.String()
}

func TestMainPortableModuleIsNotHeldByAMacJobNobodyRan(t *testing.T) {
	m := &macWait{jobs: linuxOK + "," + skipped + "," + macNever, v: darwingate.Verdict{Module: true}, polls: 2}
	code, out, errs := m.run(t)
	if code != 0 || m.reruns != 0 || !strings.Contains(out, `job "test (macos)" of run "ci"`) ||
		!strings.Contains(out, "no darwin-specific code") {
		t.Fatalf("exit %d, %d rerun(s): %s%s", code, m.reruns, out, errs)
	}
	// Three polls, one reading of the jobs and one of the module.
	if m.listed != 3 || m.jobReads != 1 || m.judged != 1 {
		t.Fatalf("listed %d, jobs read %d, judged %d", m.listed, m.jobReads, m.judged)
	}
}

func TestMainAnotherGreenRunCounts(t *testing.T) {
	m := &macWait{jobs: macNever, others: []string{run1("lint", "completed", "success")}, v: darwingate.Verdict{Module: true}}
	if code, out, errs := m.run(t); code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errs)
	}
}

func TestMainMacJobIsStillRequired(t *testing.T) {
	portable := darwingate.Verdict{Module: true}
	cases := map[string]*macWait{
		"darwin-specific":        {jobs: linuxOK + "," + macNever, v: darwingate.Verdict{Module: true, Darwin: "x"}},
		"no module":              {jobs: linuxOK + "," + macNever},
		"unread module":          {jobs: linuxOK + "," + macNever, v: portable, err: errors.New("boom")},
		"something else is red":  {jobs: linuxRed + "," + macNever, v: portable},
		"nothing else is green":  {jobs: skipped + "," + macNever, v: portable, others: []string{run1("lint", "completed", "skipped")}},
		"unread jobs":            {v: portable},
		"a run with no red jobs": {jobs: linuxOK, v: portable},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			code, out, errs := m.run(t)
			if code != 1 || strings.Contains(out, "no darwin-specific code") {
				t.Fatalf("exit %d: %s%s", code, out, errs)
			}
			if m.err != nil && !strings.Contains(errs, "is not known, so the macOS job is required: boom") {
				t.Fatalf("it did not say why: %s", errs)
			}
		})
	}
}

func TestAnUnreadJobListingIsAskedAgain(t *testing.T) {
	oh := httpDo
	t.Cleanup(func() { httpDo = oh })
	refused := true
	httpDo = func(*http.Request) (*http.Response, error) {
		if refused {
			return nil, errors.New("connection refused")
		}
		rec := httptest.NewRecorder()
		fmt.Fprintf(rec, `{"jobs":[%s]}`, macNever)
		return rec.Result(), nil
	}
	var x macExcuse
	r := workflowRun{ID: 7, Name: "ci", RunAttempt: 1}
	if m := x.read("t", "o/r", r); len(m.excusable) != 0 {
		t.Fatalf("an unread listing excused %v", m.excusable)
	}
	refused = false
	if m := x.read("t", "o/r", r); len(m.excusable) != 1 {
		t.Fatalf("the unread answer was remembered: %+v", m)
	}
}
