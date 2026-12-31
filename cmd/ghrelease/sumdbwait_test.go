package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/darwingate"
	"github.com/go-gitsafe/gitsafe/sumdb"
	"golang.org/x/mod/module"
)

// No test of this package may run the real go command: every run reaches the
// wait through this seam, which answers "verified" unless a test says otherwise.
func TestMain(m *testing.M) {
	waitSumdb = func(context.Context, []module.Version, sumdb.Options) sumdb.Result {
		return sumdb.Result{Status: sumdb.StatusVerified, Message: "stub"}
	}
	preflightSumdb = func(context.Context, []module.Version) sumdb.Result {
		return sumdb.Result{Status: sumdb.StatusVerified}
	}
	// Nor is one of them about the macOS rule unless it says so (darwin_test.go).
	judgeDarwin = func(string, string, string) (darwingate.Verdict, error) { return darwingate.Verdict{}, nil }
	os.Exit(m.Run())
}

type sumdbCall struct {
	mods []module.Version
	o    sumdb.Options
}

// stubSumdb answers res and records what it was asked.
func stubSumdb(t *testing.T, res sumdb.Result) *[]sumdbCall {
	t.Helper()
	var calls []sumdbCall
	old := waitSumdb
	t.Cleanup(func() { waitSumdb = old })
	waitSumdb = func(_ context.Context, mods []module.Version, o sumdb.Options) sumdb.Result {
		calls = append(calls, sumdbCall{mods, o})
		return res
	}
	return &calls
}

var green = [][]string{{run1("ci", "completed", "success")}}

func TestModulePathOfATag(t *testing.T) {
	for _, c := range []struct{ repo, tag, path, ver string }{
		{"o/r", "v1.2.3", "github.com/o/r", "v1.2.3"},
		{"o/r", "v0.9.0", "github.com/o/r", "v0.9.0"},
		{"o/r", "v2.0.0", "github.com/o/r/v2", "v2.0.0"},
		{"o/r", "sub/v1.0.0", "github.com/o/r/sub", "v1.0.0"},
		{"o/r", "sub/v3.1.0", "github.com/o/r/sub/v3", "v3.1.0"},
		{"o/r", "sub/v3/v3.1.0", "github.com/o/r/sub/v3", "v3.1.0"},
		{"o/r", "v1.0.0-rc.1", "github.com/o/r", "v1.0.0-rc.1"},
	} {
		p, v, err := modulePath(c.repo, c.tag)
		if err != nil || p != c.path || v != c.ver {
			t.Errorf("%s %s: %q %q %v, want %q %q", c.repo, c.tag, p, v, err, c.path, c.ver)
		}
	}
	for _, bad := range []string{"", "1.0.0", "vx", "sub/1.0.0"} {
		if _, _, err := modulePath("o/r", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A tag that names no module is never a pass, and nothing is asked.
func TestSumdbWaitOfAnUnshapedTagIsUnverified(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	var o, e strings.Builder
	if code := sumdbWait("o/r", "nonsense", time.Minute, &o, &e); code != exitSumdbUnverified || len(*calls) != 0 || !strings.Contains(e.String(), "NOT verified on sumdb") {
		t.Fatalf("exit %d calls %d err %q", code, len(*calls), e.String())
	}
}

func TestSumdbVerifiedExitsZeroAndAsksTheDerivedModule(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	code, g, out, errs := scenario(t, green)
	if code != 0 || len(g.release) != 1 || len(*calls) != 1 {
		t.Fatalf("exit %d release %v calls %d: %s", code, g.release, len(*calls), errs)
	}
	c := (*calls)[0]
	if len(c.mods) != 1 || c.mods[0] != (module.Version{Path: "github.com/o/r", Version: "v1.0.0"}) || c.o.Deadline != defaultWaitSumdb {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(out, "is verified on the checksum database") {
		t.Fatalf("stdout %q", out)
	}
}

func TestSumdbDeadlineFlagIsPassed(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	if code, _, _, errs := scenario(t, green, "--wait-sumdb", "7m"); code != 0 || len(*calls) != 1 || (*calls)[0].o.Deadline != 7*time.Minute {
		t.Fatalf("exit %d calls %+v: %s", code, *calls, errs)
	}
}

// Never a pass: absent or unread says "released, NOT yet verified on sumdb" and
// has its own status; the tag and the release stand.
func TestSumdbAbsentOrUnreadIsNeverAPass(t *testing.T) {
	for _, c := range []struct {
		st   sumdb.Status
		code int
	}{
		{sumdb.StatusAbsent, 6}, {sumdb.StatusUnread, 6}, {sumdb.StatusMismatch, 7},
	} {
		stubSumdb(t, sumdb.Result{Status: c.st, Message: "because"})
		code, g, _, errs := scenario(t, green)
		if code != c.code || len(g.tagged) != 1 || len(g.release) != 1 || !strings.Contains(errs, "released") || !strings.Contains(errs, "because") {
			t.Errorf("%s: exit %d tagged %v released %v err %q", c.st, code, g.tagged, g.release, errs)
		}
		if c.code == 6 && !strings.Contains(errs, "NOT yet verified on sumdb") {
			t.Errorf("%s: %q", c.st, errs)
		}
	}
}

// Defence in depth: a NotPublic answer from the wait itself is never a pass.
func TestSumdbNotPublicFromTheWaitIsNeverExitZero(t *testing.T) {
	stubSumdb(t, sumdb.Result{Status: sumdb.StatusNotPublic, Message: "matches GOPRIVATE"})
	code, _, _, errs := scenario(t, green)
	if code != exitSumdbUnverified || !strings.Contains(errs, "NOT verified on sumdb") || !strings.Contains(errs, "GOPRIVATE") {
		t.Fatalf("exit %d err %q", code, errs)
	}
}

func TestNoSumdbNeedsAReasonAndIsStamped(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusAbsent})
	if code, g, _, errs := scenario(t, green, "--no-sumdb", "  "); code != 2 || len(g.tagged) != 0 || !strings.Contains(errs, "--no-sumdb needs a reason") {
		t.Fatalf("empty reason: exit %d tagged %v err %q", code, g.tagged, errs)
	}
	code, g, out, errs := scenario(t, green, "--no-sumdb", "the module is mirrored privately")
	if code != 0 || len(g.release) != 1 || len(*calls) != 0 || !strings.Contains(out, "not waiting for the checksum database") {
		t.Fatalf("exit %d release %v calls %d out %q err %q", code, g.release, len(*calls), out, errs)
	}
	// The stamp is in the RELEASE NOTES, with the reason (S2: removing the
	// `relStamp += sumdbStamp` line must turn this red).
	if n := strings.Join(g.notes, "\n"); !strings.Contains(n, "WITHOUT waiting for the checksum database") || !strings.Contains(n, "the module is mirrored privately") {
		t.Fatalf("release notes carry no stamp: %q", n)
	}
}

func TestWaitSumdbMustBePositive(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	for _, d := range []string{"0", "-1m"} {
		if code, g, _, errs := scenario(t, green, "--wait-sumdb", d); code != 2 || len(g.tagged) != 0 || len(*calls) != 0 || !strings.Contains(errs, "--wait-sumdb") {
			t.Errorf("%s: exit %d tagged %v err %q", d, code, g.tagged, errs)
		}
	}
	// With the opt-out the duration is not read.
	if code, _, _, errs := scenario(t, green, "--wait-sumdb", "0", "--no-sumdb", "because"); code != 0 {
		t.Errorf("exit %d: %s", code, errs)
	}
}

func TestDryRunDoesNotWaitAndSaysWhat(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	code, g, out, errs := scenario(t, green, "--dry-run")
	if code != 0 || len(g.tagged) != 0 || len(*calls) != 0 || !strings.Contains(out, "wait up to 45m0s for the checksum database") {
		t.Fatalf("exit %d calls %d out %q err %q", code, len(*calls), out, errs)
	}
}
