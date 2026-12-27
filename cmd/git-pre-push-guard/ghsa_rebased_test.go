package main

import "testing"

// A branch rebased onto the default branch: the remote's old tip of the branch
// is no ancestor of the new head, so the range "new --not old" holds every
// upstream commit. What the remote reports as its tips is not published by
// this push (git-rev-list(1) --not; githooks(5) pre-push).
func rebasedFixture(t *testing.T) (run func(...string) string, upstream, old string) {
	t.Helper()
	run = repoT(t)
	base := run("rev-parse", "HEAD")
	run("checkout", "-q", "-b", "old-branch")
	old = commitFile(t, run, "o.txt", "o\n", "old branch work")
	run("checkout", "-q", "-b", "main2", base)
	upstream = commitFile(t, run, "u.txt", "u\n", "upstream fix "+synthID("mpqr"))
	run("checkout", "-q", "-b", "feature", upstream)
	return run, upstream, old
}

func withTips(t *testing.T, tips []string) {
	t.Helper()
	saved := remoteTips
	t.Cleanup(func() { remoteTips = saved })
	remoteTips = func(string) []string { return tips }
}

func TestARebasedBranchIsNotRefusedForCommitsTheRemoteHolds(t *testing.T) {
	run, upstream, old := rebasedFixture(t)
	head := commitFile(t, run, "f.txt", "f\n", "clean feature work")
	withTips(t, []string{upstream, old})
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/feature", head, old)); c != 0 {
		t.Errorf("upstream commit on the remote was judged: %d %s", c, out)
	}
}

func TestARebasedBranchStillRefusedForItsOwnNewCommit(t *testing.T) {
	run, upstream, old := rebasedFixture(t)
	head := commitFile(t, run, "f.txt", "f\n", "own work "+synthID("vwxc"))
	withTips(t, []string{upstream, old})
	c, out := remoteJudge(t, "origin", refsFor("refs/heads/feature", head, old))
	if c != 1 {
		t.Errorf("new commit with an unpublished id passed: %d %s", c, out)
	}
}

// When the remote cannot be asked the range keeps the upstream commits: a
// refusal, never a pass.
func TestARebasedBranchIsRefusedWhenTheRemoteRefsAreUnreadable(t *testing.T) {
	run, _, old := rebasedFixture(t)
	head := commitFile(t, run, "f.txt", "f\n", "clean feature work")
	withTips(t, nil)
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/feature", head, old)); c != 1 {
		t.Errorf("unreadable remote refs narrowed the range: %d %s", c, out)
	}
	// a tip git cannot use falls back to the wider range as well
	withTips(t, []string{abc})
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/feature", head, old)); c != 1 {
		t.Errorf("unusable tip narrowed the range: %d %s", c, out)
	}
}
