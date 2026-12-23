package main

import (
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/sumdb"
)

const issuesHelp = "Usage: ghmerge [flags]\n      --issues-waiver string   merge anyway\n      --no-review string\n"

func TestIssuesWaiverIsPassedToGhmerge(t *testing.T) {
	g := newWaiveMain()
	g.script = [][]string{{run1("ci", "completed", "success")}}
	g.help = issuesHelp
	if code, _, errs := waiveScenario(t, g, "--issues-waiver", "tracking issue"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if got := strings.Join(g.mergeFlags, "|"); got != "--issues-waiver|tracking issue|--no-review|"+testWhy {
		t.Errorf("ghmerge got %q", got)
	}
}

func TestEmptyIssuesWaiverIsRefusedBeforeAnyCall(t *testing.T) {
	g := newWaiveMain()
	g.help = issuesHelp
	code, _, errs := waiveScenario(t, g, "--issues-waiver", " ")
	if code != 2 || g.requests != 0 || g.ran != 0 || !strings.Contains(errs, "needs a reason") {
		t.Errorf("exit %d, %d requests: %s", code, g.requests, errs)
	}
}

func TestOldGhmergeWithoutTheGateIsRefusedBeforeAnyCall(t *testing.T) {
	g := newWaiveMain() // help lists only --waive
	code, _, errs := waiveScenario(t, g, "--issues-waiver", "why")
	if code != 1 || g.requests != 0 || g.ran != 0 || !strings.Contains(errs, "no issues gate") {
		t.Errorf("exit %d, %d requests: %s", code, g.requests, errs)
	}
}

// ghmerge exit 3: merged, but an issue could not be closed. The merge commit
// exists, so the tag is cut; the status still says the job is unfinished.
func TestMergedButIssueOpenStillTagsAndExitsNonZero(t *testing.T) {
	g := newWaiveMain()
	g.script = [][]string{{run1("ci", "completed", "success")}}
	g.mergeErr = errMergedIssuesOpen
	code, _, errs := waiveScenario(t, g)
	if code != 1 || !g.tagged() || !strings.Contains(errs, "the run will exit 1") {
		t.Errorf("exit %d, tagged %v: %s", code, g.tagged(), errs)
	}
}

// Review #204 S5: open issues must not mask a sumdb verdict (6, 7).
func TestOpenIssuesDoNotMaskASumdbVerdict(t *testing.T) {
	for _, c := range []struct {
		st   sumdb.Status
		want int
	}{{sumdb.StatusAbsent, 6}, {sumdb.StatusMismatch, 7}, {sumdb.StatusVerified, 1}} {
		stubSumdb(t, sumdb.Result{Status: c.st, Message: "because"})
		g := newWaiveMain()
		g.script = [][]string{{run1("ci", "completed", "success")}}
		g.mergeErr = errMergedIssuesOpen
		if code, _, errs := waiveScenario(t, g); code != c.want {
			t.Errorf("%s: exit %d, want %d: %s", c.st, code, c.want, errs)
		}
	}
}

func TestAnyOtherMergeErrorStillStopsBeforeTagging(t *testing.T) {
	g := newWaiveMain()
	g.mergeErr = errTest("refused")
	if code, _, _ := waiveScenario(t, g); code != 1 || g.tagged() {
		t.Errorf("exit %d, tagged %v", code, g.tagged())
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

const commitMessageHelp = "Usage: ghmerge [flags]\n      --commit-message string   squash message\n      --no-review string\n"

func TestCommitMessageIsPassedToGhmerge(t *testing.T) {
	g := newWaiveMain()
	g.script = [][]string{{run1("ci", "completed", "success")}}
	g.help = commitMessageHelp
	if code, _, errs := waiveScenario(t, g, "--commit-message", "Refs #7"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if got := strings.Join(g.mergeFlags, "|"); got != "--commit-message|Refs #7|--no-review|"+testWhy {
		t.Errorf("ghmerge got %q", got)
	}
}

func TestEmptyCommitMessageIsRefusedBeforeAnyCall(t *testing.T) {
	g := newWaiveMain()
	g.help = commitMessageHelp
	code, _, errs := waiveScenario(t, g, "--commit-message", " ")
	if code != 2 || g.requests != 0 || g.ran != 0 || !strings.Contains(errs, "needs a message") {
		t.Errorf("exit %d, %d requests: %s", code, g.requests, errs)
	}
}

func TestOldGhmergeWithoutCommitMessageIsRefusedBeforeAnyCall(t *testing.T) {
	g := newWaiveMain()
	code, _, errs := waiveScenario(t, g, "--commit-message", "x")
	if code != 1 || g.requests != 0 || g.ran != 0 || !strings.Contains(errs, "no --commit-message") {
		t.Errorf("exit %d, %d requests: %s", code, g.requests, errs)
	}
}
