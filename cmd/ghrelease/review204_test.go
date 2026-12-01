package main

import (
	"context"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/sumdb"
	"golang.org/x/mod/module"
)

// stubPreflight answers the environment check made before anything is merged.
func stubPreflight(t *testing.T, res sumdb.Result) {
	t.Helper()
	old := preflightSumdb
	t.Cleanup(func() { preflightSumdb = old })
	preflightSumdb = func(context.Context, []module.Version) sumdb.Result { return res }
}

// Review #204 M2: an inherited GOSUMDB=off / GOPRIVATE match / other database is
// an opt-out nobody typed: it is stamped in the release notes like --no-sumdb,
// nothing is waited for, and the exit is 6, never 0.
func TestReview204InheritedOptOutIsStampedAndNotExitZero(t *testing.T) {
	stubPreflight(t, sumdb.Result{Status: sumdb.StatusNotPublic, Message: "GOSUMDB=off: there is no checksum database to wait for"})
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	code, g, out, errs := scenario(t, green)
	notes := strings.Join(g.notes, "\n")
	if code != exitSumdbUnverified || len(*calls) != 0 || len(g.release) != 1 {
		t.Fatalf("exit %d calls %d release %v out %q err %q", code, len(*calls), g.release, out, errs)
	}
	if !strings.Contains(notes, "WITHOUT waiting for the checksum database") || !strings.Contains(notes, "GOSUMDB=off") {
		t.Fatalf("release notes do not carry the opt-out: %q", notes)
	}
	if !strings.Contains(errs, "released, NOT verified on sumdb (GOSUMDB=off") {
		t.Fatalf("stderr %q", errs)
	}
}

// A tag that names no module is not this check's to judge, and nothing is asked.
func TestReview204InheritedOptOutOfAnUnshapedTagAsksNothing(t *testing.T) {
	asked := false
	old := preflightSumdb
	t.Cleanup(func() { preflightSumdb = old })
	preflightSumdb = func(context.Context, []module.Version) sumdb.Result {
		asked = true
		return sumdb.Result{Status: sumdb.StatusNotPublic, Message: "x"}
	}
	if why := inheritedOptOut("o/r", "nonsense"); why != "" || asked {
		t.Fatalf("why %q asked %v", why, asked)
	}
	if why := inheritedOptOut("o/r", "v1.0.0"); why != "x" || !asked {
		t.Fatalf("why %q asked %v", why, asked)
	}
}

// The typed opt-out wins: --no-sumdb with an opting-out environment is the
// operator's choice and exits 0 with its own reason stamped.
func TestReview204TypedOptOutIsNotOverriddenByTheEnvironment(t *testing.T) {
	stubPreflight(t, sumdb.Result{Status: sumdb.StatusNotPublic, Message: "GOSUMDB=off"})
	code, g, _, errs := scenario(t, green, "--no-sumdb", "private mirror")
	if code != 0 || len(g.release) != 1 || !strings.Contains(strings.Join(g.notes, "\n"), "private mirror") {
		t.Fatalf("exit %d release %v err %q", code, g.release, errs)
	}
}

// A preflight that could not read the environment does not block: the wait says it.
func TestReview204UnreadPreflightLeavesTheWaitToSay(t *testing.T) {
	stubPreflight(t, sumdb.Result{Status: sumdb.StatusUnread, Message: "go env: boom"})
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	if code, _, _, errs := scenario(t, green); code != 0 || len(*calls) != 1 {
		t.Fatalf("exit %d calls %d err %q", code, len(*calls), errs)
	}
}

// Review #204 S3: a --wait-sumdb above sumdb's cap is refused BEFORE the merge,
// the tag and the release.
func TestReview204WaitSumdbAboveCapIsRefusedBeforeTagging(t *testing.T) {
	stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	code, g, _, errs := scenario(t, green, "--wait-sumdb", "25h")
	if code != 2 || len(g.tagged) != 0 || !strings.Contains(errs, "--wait-sumdb") {
		t.Fatalf("25h was accepted before tagging: exit %d tagged %v err %q", code, g.tagged, errs)
	}
}

// Review #204 S7: --release-only says the wait was skipped.
func TestReview204ReleaseOnlySaysTheSumdbWaitWasSkipped(t *testing.T) {
	calls := stubSumdb(t, sumdb.Result{Status: sumdb.StatusVerified})
	_, _, out, _ := scenario(t, green, "--release-only", "o/r", "v1.0.0")
	if len(*calls) != 0 || !strings.Contains(out, "wait for the checksum database was skipped") {
		t.Fatalf("calls %d out %q", len(*calls), out)
	}
}
