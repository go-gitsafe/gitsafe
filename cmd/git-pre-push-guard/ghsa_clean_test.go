package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// realRemoteTips is the production lookup, which TestMain replaces by a stub.
var realRemoteTips = remoteTips

// tipsOf calls realRemoteTips and turns a crash into a failed assertion: a
// remote that gives no answer (absent, rewritten, too many refs) must yield no
// tips, and code that reads the tips of that missing answer is a wrong result,
// not luck.
func tipsOf(t *testing.T, url string) (got []string) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("remoteTips(%s) crashed instead of answering: %v", url, r)
		}
	}()
	return realRemoteTips(url)
}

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

// Remote-tracking refs carry no provenance: a remote repointed with set-url
// keeps the refs it fetched from the old URL, so they are never trusted.
func TestTrackingRefsOfARepointedRemoteAreNotTrusted(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("remote", "add", "up", pubURL)
	run("update-ref", "refs/remotes/up/main", sha)
	if c, out := remoteJudge(t, "up", refsFor("refs/heads/main", sha, zero40)); c != 1 {
		t.Errorf("commit held by a tracking ref: %d %s", c, out)
	}
}

// A push that creates a branch scans what the remote does not report as its
// tips: asked with provenance, so a long-lived repository is not rescanned.
func TestACreatingPushExcludesTheTipsTheRemoteReports(t *testing.T) {
	run := repoT(t)
	old := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	head := commitFile(t, run, "b.txt", "y\n", "clean")
	refs := refsFor("refs/heads/new", head, zero40)
	if c, out := remoteJudge(t, "origin", refs); c != 1 {
		t.Fatalf("remote unreadable, whole history scanned: %d %s", c, out)
	}
	saved := remoteTips
	t.Cleanup(func() { remoteTips = saved })
	remoteTips = func(string) []string { return []string{old} }
	if c, out := remoteJudge(t, "origin", refs); c != 0 {
		t.Errorf("commit the remote holds was scanned: %d %s", c, out)
	}
	// a tip git cannot use falls back to the whole history, never to a pass
	remoteTips = func(string) []string { return []string{abc} }
	if c, out := remoteJudge(t, "origin", refs); c != 1 {
		t.Errorf("unusable tip: %d %s", c, out)
	}
}

// remoteTips reads a real remote: the tips this repository holds, nothing else.
func TestRemoteTipsAreReadFromTheRemote(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "one")
	bare := filepath.Join(t.TempDir(), "r.git")
	run("clone", "--bare", ".", bare)
	run("update-ref", "refs/heads/other", sha)
	got := tipsOf(t, bare)
	if len(got) != 1 || got[0] != sha {
		t.Errorf("tips: %v", got)
	}
	if got := tipsOf(t, filepath.Join(t.TempDir(), "absent")); got != nil {
		t.Errorf("unreadable remote: %v", got)
	}
	// more refs than the bound: none are used, the whole history is scanned
	commitFile(t, run, "c.txt", "z\n", "two")
	run("push", bare, "HEAD:refs/heads/two")
	old := maxRemoteTips
	t.Cleanup(func() { maxRemoteTips = old })
	maxRemoteTips = 1
	if got := tipsOf(t, bare); got != nil {
		t.Errorf("above the bound: %v", got)
	}
	maxRemoteTips = 2
	if got := tipsOf(t, bare); len(got) != 2 {
		t.Errorf("at the bound: %v", got)
	}
}

// ls-remote applies url.*.insteadOf again: with a mirror for fetches it would
// answer for the mirror, so a rewritten URL yields no exclusions.
func TestTipsOfARewrittenURLAreNotUsed(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "one")
	bare := filepath.Join(t.TempDir(), "r.git")
	run("clone", "--bare", ".", bare)
	mirror := filepath.Join(t.TempDir(), "m.git")
	run("clone", "--bare", ".", mirror)
	if got := tipsOf(t, bare); len(got) != 1 || got[0] != sha {
		t.Fatalf("control, no rewrite: %v", got)
	}
	run("config", "url."+mirror+".insteadOf", bare)
	if got := tipsOf(t, bare); got != nil {
		t.Errorf("tips of a rewritten URL: %v", got)
	}
}

// With several created refs the remote is asked once.
func TestTheRemoteIsAskedOncePerPush(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "clean")
	saved := remoteTips
	t.Cleanup(func() { remoteTips = saved })
	n := 0
	remoteTips = func(string) []string { n++; return nil }
	refs := append(refsFor("refs/heads/a", sha, zero40), refsFor("refs/heads/b", sha, zero40)...)
	if c, out := remoteJudge(t, "origin", refs); c != 0 || n != 1 {
		t.Errorf("asked %d times: %d %s", n, c, out)
	}
}

// gist.github.com is GitHub's but not owner/repo; ext:: runs a command line.
func TestGistAndExtSpellingsAreRefusedNotWavedThrough(t *testing.T) {
	for _, raw := range []string{"git@gist.github.com:0123abcd.git", "ext::ssh git@github.com o/r", "https://gist.github.com/0123abcd.git"} {
		if _, _, ok, gh := githubRepoKind(raw); ok || !gh {
			t.Errorf("%s: ok=%v github=%v", raw, ok, gh)
		}
	}
}

// An id used as the name of a directory that holds no blob is named by neither
// a diff nor a blob listing: tree entries are listed too.
func TestAnIdNamingAnEmptyTreeEntryRefuses(t *testing.T) {
	run := repoT(t)
	mktree := func(in string) string {
		cmd := exec.Command("git", "mktree")
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	empty := mktree("")
	tree := mktree("040000 tree " + empty + "\t" + synthID("mpqr") + "\n")
	if c, o := remoteJudge(t, "origin", refsFor("refs/tags/t", tree, zero40)); c != 1 {
		t.Errorf("tree: %d %s", c, o)
	}
	commit := run("commit-tree", tree, "-m", "clean")
	if c, o := remoteJudge(t, "origin", refsFor("refs/heads/main", commit, zero40)); c != 1 {
		t.Errorf("commit: %d %s", c, o)
	}
}

// git failing on the type lookups refuses: a tagged blob has no rev-list to
// fail after it, and a transient fatal error must not read as a clean push.
func TestAFailedTypeLookupRefuses(t *testing.T) {
	noTag := []string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	run := repoT(t)
	commitFile(t, run, "a.txt", "see "+synthID("mpqr")+"\n", "doc")
	blob := run("rev-parse", "HEAD:a.txt")
	run(append(noTag, "tag", "-a", "-m", "clean", "tb", blob)...)
	tag := run("rev-parse", "tb")
	commit := run("rev-parse", "HEAD")
	for _, tc := range []struct{ name, sha string }{{"tag of a blob", tag}, {"commit", commit}} {
		old := gitNoReplace
		t.Cleanup(func() { gitNoReplace = old })
		gitNoReplace = func(args ...string) (string, error) {
			// the top-level lookup of a commit, or the lookup of a tag's target
			if len(args) > 2 && args[0] == "cat-file" && args[1] == "-t" && (tc.name == "commit" || args[2] != tc.sha) {
				return "", errors.New("injected: git failed")
			}
			return old(args...)
		}
		if c, out := remoteJudge(t, "origin", refsFor("refs/tags/x", tc.sha, zero40)); c != 1 || !strings.Contains(out, "git could not") {
			t.Errorf("%s: %d %s", tc.name, c, out)
		}
		gitNoReplace = old
	}
}

// "cat-file -e" decides between a missing object (left to git) and a failure
// (refused): a failing -e is not "missing", and a real missing object is.
func TestTheExistenceCheckSeparatesMissingFromFailed(t *testing.T) {
	repoT(t)
	old := gitNoReplace
	t.Cleanup(func() { gitNoReplace = old })
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/x", abc, zero40)); c != 0 {
		t.Errorf("missing object: %d %s", c, out)
	}
	gitNoReplace = func(args ...string) (string, error) {
		if len(args) > 1 && args[0] == "cat-file" && (args[1] == "-t" || args[1] == "-e") {
			return "", errors.New("injected: git failed")
		}
		return old(args...)
	}
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/x", abc, zero40)); c != 1 {
		t.Errorf("failing existence check: %d %s", c, out)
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
