package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/darwingate"
)

func verdict(t *testing.T, v darwingate.Verdict, err error) {
	t.Helper()
	old := judgeDarwin
	judgeDarwin = func(_, _, sha string) (darwingate.Verdict, error) {
		if sha != headSHA {
			t.Errorf("judged %q, not the head", sha)
		}
		return v, err
	}
	t.Cleanup(func() { judgeDarwin = old })
}

var (
	darwinModule   = darwingate.Verdict{Module: true, Darwin: "x_darwin.go is built for darwin"}
	portableModule = darwingate.Verdict{Module: true}
)

// macFake is waiveFake's pull request with jobs that say what they run on.
func macFake(mac string) *waiveFake {
	f := newWaiveFake()
	f.runs[1] = checkrun(2, "test (macos-latest)", "2026-11-04T10:00:00Z", mac)
	linux := map[string]any{"id": 1, "status": "completed", "conclusion": "success", "labels": []string{"ubuntu-latest"}}
	job := unstartedJob(2)
	job["labels"] = []string{"macos-latest"}
	job["conclusion"] = mac
	if mac == "success" {
		job["runner_id"], job["steps"] = 3, []any{map[string]any{"status": "completed"}}
	}
	f.jobs[1], f.jobs[2] = linux, job
	return f
}

func merge1(t *testing.T, f *waiveFake) (int, string, string) {
	t.Helper()
	f.serve(t)
	return try(t, "go-gitsafe/gitsafe", "1")
}

func TestDarwinModuleWithASuccessfulMacJobMerges(t *testing.T) {
	verdict(t, darwinModule, nil)
	f := macFake("success")
	if code, _, errb := merge1(t, f); code != 0 || !f.merged() {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

func TestDarwinModuleRefusesWithoutASuccessfulMacJob(t *testing.T) {
	for _, mac := range []string{"cancelled", "skipped", "neutral", "absent"} {
		t.Run(mac, func(t *testing.T) {
			verdict(t, darwinModule, nil)
			f := macFake(mac)
			if mac == "absent" {
				f.runs = f.runs[:1]
			}
			code, _, errb := merge1(t, f)
			if code != 1 || f.merged() || !strings.Contains(errb, "darwin-specific code (x_darwin.go") ||
				!strings.Contains(errb, "no macOS job succeeded on head "+headSHA) {
				t.Fatalf("exit %d merged %v: %s", code, f.merged(), errb)
			}
		})
	}
}

func TestDarwinModuleSaysWhenAJobCouldNotBeRead(t *testing.T) {
	verdict(t, darwinModule, nil)
	f := macFake("success")
	delete(f.jobs, 2)
	code, _, errb := merge1(t, f)
	if code != 1 || f.merged() || !strings.Contains(errb, "a job could not be read") {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

func TestDarwinModuleStillTakesTheWaiver(t *testing.T) {
	verdict(t, darwinModule, nil)
	f := macFake("cancelled")
	f.serve(t)
	code, out, errb := try(t, waiveArgs()...)
	if code != 0 || strings.Join(f.events, ",") != "stamp,merge" {
		t.Fatalf("exit %d %v: %s%s", code, f.events, out, errb)
	}
}

// Waiving some other job does not stand for the macOS one.
func TestDarwinModuleIsNotSatisfiedByAWaivedLinuxJob(t *testing.T) {
	verdict(t, darwinModule, nil)
	f := macFake("cancelled")
	f.runs = []map[string]any{f.runs[0], checkrun(3, "slow", "2026-11-04T10:00:00Z", "cancelled")}
	job := unstartedJob(3)
	job["labels"] = []string{"ubuntu-latest"}
	f.jobs[3] = job
	f.serve(t)
	code, _, errb := try(t, "--waive", "slow", "--evidence", evidenceURL, "go-gitsafe/gitsafe", "1")
	if code != 1 || len(f.events) != 0 || !strings.Contains(errb, "no macOS job succeeded") {
		t.Fatalf("exit %d %v: %s", code, f.events, errb)
	}
}

func TestPortableModuleIsNotHeldByAMacJobNobodyRan(t *testing.T) {
	for _, concl := range []string{"cancelled", "failure"} {
		t.Run(concl, func(t *testing.T) {
			verdict(t, portableModule, nil)
			f := macFake(concl)
			code, out, errb := merge1(t, f)
			if code != 0 || !f.merged() || !strings.Contains(out, "test (macos-latest) was never started") {
				t.Fatalf("exit %d: %s%s", code, out, errb)
			}
		})
	}
}

func TestPortableModuleStillRefuses(t *testing.T) {
	cases := map[string]func(f *waiveFake){
		"a mac job that ran and failed": func(f *waiveFake) { f.jobs[2]["runner_id"] = 3 },
		"a job that is not macOS":       func(f *waiveFake) { f.jobs[2]["labels"] = []string{"ubuntu-24.04-arm"} },
		"a job that cannot be read":     func(f *waiveFake) { delete(f.jobs, 2) },
		"nothing else succeeded": func(f *waiveFake) {
			f.runs[0] = checkrun(1, "test (ubuntu-latest)", "2026-11-04T10:00:00Z", "skipped")
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			verdict(t, portableModule, nil)
			f := macFake("cancelled")
			edit(f)
			code, _, errb := merge1(t, f)
			if code != 1 || f.merged() || !strings.Contains(errb, "test (macos-latest) cancelled") {
				t.Fatalf("exit %d: %s", code, errb)
			}
		})
	}
}

// No go.mod at the root: nothing changes, so the cancelled job still refuses.
func TestNoModuleChangesNothing(t *testing.T) {
	verdict(t, darwingate.Verdict{}, nil)
	f := macFake("cancelled")
	if code, _, errb := merge1(t, f); code != 1 || f.merged() {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

func TestUnreadModuleRefusesWithTheUnreadStatus(t *testing.T) {
	verdict(t, darwingate.Verdict{}, errors.New("boom"))
	f := macFake("success")
	code, _, errb := merge1(t, f)
	if code != 5 || f.merged() || !strings.Contains(errb, "UNREAD") {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

// The shipped judge asks GitHub for the tree of the head.
func TestTheShippedJudgeReadsTheTree(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/git/trees/"+headSHA || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("asked %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"tree":[{"path":"README.md","type":"blob"}]}`)
	}))
	t.Cleanup(s.Close)
	was := apiBase
	apiBase = s.URL
	t.Cleanup(func() { apiBase = was })
	v, err := realJudge("tok", "o/r", headSHA)
	if err != nil || v.Module {
		t.Fatalf("%+v %v", v, err)
	}
}
