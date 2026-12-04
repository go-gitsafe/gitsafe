package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func remoteJudge(t *testing.T, remote string, refs []byte) (int, string) {
	t.Helper()
	f := draftAPI()
	old := ghsaAPI
	ghsaAPI = f.get
	t.Cleanup(func() { ghsaAPI = old })
	var b bytes.Buffer
	c := judgeGHSA([]string{remote, pubURL}, refs, &b)
	return c, b.String()
}

func TestCleanNonCommitRefsPass(t *testing.T) {
	noTag := []string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	run := repoT(t)
	run(append(noTag, "tag", "-a", "v1", "-m", "clean")...)
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/v1", run("rev-parse", "v1"), zero40)); c != 0 {
		t.Errorf("clean annotated tag: %d %s", c, out)
	}
	commitFile(t, run, "a.txt", "x\n", "doc")
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/t", run("rev-parse", "HEAD^{tree}"), zero40)); c != 0 {
		t.Errorf("clean tree: %d %s", c, out)
	}
}

func TestCleanBlobRefsPass(t *testing.T) {
	noTag := []string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	run := repoT(t)
	commitFile(t, run, "a.txt", "x\n", "doc")
	blob := run("rev-parse", "HEAD:a.txt")
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/b", blob, zero40)); c != 0 {
		t.Errorf("clean blob: %d %s", c, out)
	}
	run(append(noTag, "tag", "-a", "-m", "clean", "tb", blob)...)
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/tb", run("rev-parse", "tb"), zero40)); c != 0 {
		t.Errorf("clean tagged blob: %d %s", c, out)
	}
}

func TestACommitReachedByTwoRefsIsReadOnce(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	refs := append(refsFor("refs/heads/main", sha, zero40), refsFor("refs/heads/other", sha, zero40)...)
	c, out := remoteJudge(t, "origin", refs)
	if c != 1 || !strings.Contains(out, " 2 place(s)") {
		t.Errorf("two refs, one commit: %d %s", c, out)
	}
}

func TestTheNamedRemoteIsTheOneWhoseTrackingRefsAreTrusted(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("remote", "add", "up", pubURL)
	run("update-ref", "refs/remotes/up/main", sha)
	if c, out := remoteJudge(t, "up", refsFor("refs/heads/main", sha, zero40)); c != 0 {
		t.Errorf("commit held by the pushed remote: %d %s", c, out)
	}
}

func TestPushToABareURLIsJudged(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "clean")
	if c, out := remoteJudge(t, pubURL, refsFor("refs/heads/main", sha, zero40)); c != 0 {
		t.Errorf("clean push to a bare URL: %d %s", c, out)
	}
	sha2 := commitFile(t, run, "a.txt", "y\n", "fix "+synthID("mpqr"))
	if c, out := remoteJudge(t, pubURL, refsFor("refs/heads/main", sha2, sha)); c != 1 || strings.Contains(out, "git could not") {
		t.Errorf("dirty push to a bare URL: %d %s", c, out)
	}
}

func TestTheRemoteNamedInTheHookIsTheOneExcluded(t *testing.T) {
	// "public" is pushed; refs/remotes/origin holds a private fork's commit
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("update-ref", "refs/remotes/origin/main", sha)
	if c, out := remoteJudge(t, "public", refsFor("refs/heads/main", sha, zero40)); c != 1 {
		t.Errorf("non-origin remote: %d %s", c, out)
	}
}

func TestAnUpdateWhoseCommitsCannotBeListedRefuses(t *testing.T) {
	run := repoT(t)
	old := run("rev-parse", "HEAD")
	commitFile(t, run, "a.txt", "x\n", "one")
	bad := commitFile(t, run, "a.txt", "y\n", "two")
	parent := run("rev-parse", "HEAD~1")
	if err := os.Remove(".git/objects/" + parent[:2] + "/" + parent[2:]); err != nil {
		t.Fatal(err)
	}
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/main", bad, old)); c != 1 || !strings.Contains(out, "git could not") {
		t.Errorf("update with a missing parent: %d %s", c, out)
	}
}
