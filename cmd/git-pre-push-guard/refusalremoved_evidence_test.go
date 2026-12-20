package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Review of pull request 243, head 57589fd: a remote-tracking ref is not evidence
// that a commit is published. The pusher can make one (git fetch of a sibling,
// git update-ref) and it goes stale. The pushed-to URL decides.

// rrPushNew judges the push of topic as a new branch to the repository's own
// remote, returning the exit code and what was said.
func rrPushNew(t *testing.T) (int, string) {
	t.Helper()
	rrAgent(t)
	return rrJudge(t, true)
}

func rrWantRefused(t *testing.T, code int, said string) {
	t.Helper()
	if code != 1 || !strings.Contains(said, "mutsweep would honour") {
		t.Fatalf("code = %d, want a refusal naming the trailer; stderr:\n%s", code, said)
	}
}

func TestATrackingRefIsNotEvidenceOfPublication(t *testing.T) {
	t.Run("a commit fetched from a sibling clone", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrTrailerCommit(t, work)
		sibling := filepath.Join(t.TempDir(), "sibling")
		rrGit(t, ".", "clone", "-q", "-b", "topic", work, sibling)
		rrGit(t, work, "remote", "add", "sibling", sibling)
		rrGit(t, work, "fetch", "-q", "sibling")
		code, said := rrPushNew(t)
		rrWantRefused(t, code, said)
	})
	t.Run("a tracking ref made by hand", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrTrailerCommit(t, work)
		rrGit(t, work, "update-ref", "refs/remotes/evil/x", "HEAD")
		code, said := rrPushNew(t)
		rrWantRefused(t, code, said)
	})
	t.Run("a remote renamed and added again over the real one", func(t *testing.T) {
		work, remote := rrRepo(t)
		rrTrailerCommit(t, work)
		sibling := filepath.Join(t.TempDir(), "sibling")
		rrGit(t, ".", "clone", "-q", "-b", "topic", work, sibling)
		rrGit(t, sibling, "remote", "rename", "origin", "elsewhere")
		rrGit(t, sibling, "remote", "add", "origin", remote)
		t.Chdir(sibling)
		rrGit(t, sibling, "update-ref", "refs/remotes/origin/topic", "topic")
		code, said := rrPushNew(t)
		rrWantRefused(t, code, said)
	})
	t.Run("a deleted remote branch whose tracking ref was kept", func(t *testing.T) {
		work, remote := rrRepo(t)
		rrTrailerCommit(t, work)
		rrGit(t, work, "push", "-q", "origin", "topic")
		rrGit(t, remote, "update-ref", "-d", "refs/heads/topic")
		rrGit(t, work, "checkout", "-qb", "again")
		rrAgent(t)
		tip := rrGit(t, work, "rev-parse", "HEAD")
		code, said := rrJudgeRefs(t, "refs/heads/again "+tip+" refs/heads/again "+strings.Repeat("0", len(tip))+"\n")
		rrWantRefused(t, code, said)
	})
}

// A tip the remote advertises and this repository does not hold may contain the
// commit: only a remote read in full, every tip held, can say it does not.
func TestTheAdviceToRewriteNeedsEveryAdvertisedTipHeld(t *testing.T) {
	work, remote := rrRepo(t)
	tip := rrTrailerCommit(t, work)
	rrGit(t, work, "push", "-q", "origin", "topic:refs/heads/x")
	other := filepath.Join(t.TempDir(), "other")
	rrGit(t, ".", "clone", "-q", "-b", "x", remote, other)
	rrWrite(t, other, "o.txt", "o\n")
	rrGit(t, other, "add", "-A")
	rrGit(t, other, "commit", "-qm", "theirs")
	rrGit(t, other, "push", "-q", "origin", "x")
	rrGit(t, work, "checkout", "-qb", "again")
	rrAgent(t)
	code, said := rrJudgeRefs(t, "refs/heads/again "+tip+" refs/heads/again "+strings.Repeat("0", len(tip))+"\n")
	// The remote's x holds the commit, in a tip this repository does not have.
	if code != 1 || !strings.Contains(said, "may already be") {
		t.Fatalf("code = %d, want a refusal saying it may be published; stderr:\n%s", code, said)
	}
	for _, bad := range []string{"--amend", "rebase -i", "does not hold"} {
		if strings.Contains(said, bad) {
			t.Errorf("the message says %q, though a tip it does not hold may contain the commit:\n%s", bad, said)
		}
	}
	if code == 1 && !strings.Contains(said, "git fetch") {
		t.Errorf("the message does not say to fetch first:\n%s", said)
	}
}

// What git cannot read in what this judge must walk is a refusal naming it, not a
// warning; a broken tracking ref is not part of the pushed history.
func TestAnUnreadableHistoryIsRefused(t *testing.T) {
	t.Run("an object missing in the commits to be pushed", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "parent")
		parent := rrGit(t, work, "rev-parse", "HEAD")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "middle")
		tip := rrTrailerCommit(t, work)
		loose := filepath.Join(work, ".git", "objects", parent[:2], parent[2:])
		if err := os.Remove(loose); err != nil {
			t.Skipf("the parent is not a loose object here: %v", err)
		}
		rrAgent(t)
		code, said := rrJudgeRefs(t, "refs/heads/topic "+tip+" refs/heads/topic "+strings.Repeat("0", len(tip))+"\n")
		if code != 1 || !strings.Contains(said, "could not read") || strings.Contains(said, "NOT checked") {
			t.Fatalf("code = %d, want a refusal naming what could not be read; stderr:\n%s", code, said)
		}
	})
	t.Run("an object missing below the remote's old tip is not in the way", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "parent")
		parent := rrGit(t, work, "rev-parse", "HEAD")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "old tip")
		old := rrGit(t, work, "rev-parse", "HEAD")
		tip := rrTrailerCommit(t, work)
		loose := filepath.Join(work, ".git", "objects", parent[:2], parent[2:])
		if err := os.Remove(loose); err != nil {
			t.Skipf("the parent is not a loose object here: %v", err)
		}
		rrAgent(t)
		code, said := rrJudgeRefs(t, "refs/heads/topic "+tip+" refs/heads/topic "+old+"\n")
		// The new commit is what is judged, and it is refused for its trailer;
		// what lies under the old tip is not read, so it cannot be "unreadable".
		if code != 1 || strings.Contains(said, "could not read") {
			t.Fatalf("code = %d, want the trailer refusal only; stderr:\n%s", code, said)
		}
	})
	t.Run("a tracking ref that names a missing object does not break a clean push", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "clean")
		rrWrite(t, work, ".git/refs/remotes/evil/x", strings.Repeat("a", 40)+"\n")
		rrAgent(t)
		if code, said := rrJudge(t, true); code != 0 || said != "" {
			t.Fatalf("code = %d, stderr %q; a ref outside the pushed history decided it", code, said)
		}
	})
	t.Run("a tracking ref that names a missing object does not hide a trailer", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrTrailerCommit(t, work)
		rrWrite(t, work, ".git/refs/remotes/evil/x", strings.Repeat("a", 40)+"\n")
		code, said := rrPushNew(t)
		rrWantRefused(t, code, said)
	})
}

// The ordinary push has no candidate and asks the remote nothing.
func TestACleanPushAsksTheRemoteNothing(t *testing.T) {
	work, _ := rrRepo(t)
	saved := askRemote
	t.Cleanup(func() { askRemote = saved })
	n := 0
	askRemote = func(string) remoteAnswer { n++; return remoteAnswer{} }
	rrAgent(t)

	rrStage(t, work)
	rrGit(t, work, "commit", "-qm", "clean")
	if code, said := rrJudge(t, true); code != 0 || said != "" {
		t.Fatalf("first push of a branch: code = %d, stderr %q", code, said)
	}
	rrGit(t, work, "tag", "v1")
	tag := rrGit(t, work, "rev-parse", "v1")
	zero := strings.Repeat("0", len(tag))
	if code, said := rrJudgeRefs(t, "refs/tags/v1 "+tag+" refs/tags/v1 "+zero+"\n"); code != 0 || said != "" {
		t.Fatalf("a tag: code = %d, stderr %q", code, said)
	}
	rrGit(t, work, "checkout", "-q", "main")
	rrGit(t, work, "merge", "-q", "--no-ff", "-m", "merge", "topic")
	main := rrGit(t, work, "rev-parse", "main")
	old := rrGit(t, work, "rev-parse", "origin/main")
	if code, said := rrJudgeRefs(t, "refs/heads/main "+main+" refs/heads/main "+old+"\n"); code != 0 || said != "" {
		t.Fatalf("a merge: code = %d, stderr %q", code, said)
	}
	rrGit(t, work, "checkout", "-q", "topic")
	rrGit(t, work, "commit", "-q", "--amend", "-m", "reworded")
	redone := rrGit(t, work, "rev-parse", "HEAD")
	if code, said := rrJudgeRefs(t, "refs/heads/topic "+redone+" refs/heads/topic "+old+"\n"); code != 0 || said != "" {
		t.Fatalf("a force push after a rebase: code = %d, stderr %q", code, said)
	}
	if n != 0 {
		t.Fatalf("a clean push asked the remote %d time(s)", n)
	}
}
