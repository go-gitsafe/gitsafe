package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// repoT makes a repository with one root commit, makes it the working
// directory, and returns a runner for git in it.
func repoT(t *testing.T) func(args ...string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "root")
	return run
}

func commitFile(t *testing.T, run func(...string) string, name, body, msg string) string {
	t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("-c", "commit.gpgsign=false", "commit", "-q", "-m", msg)
	return run("rev-parse", "HEAD")
}

func refsFor(ref, sha, remoteSHA string) []byte {
	return []byte(ref + " " + sha + " " + ref + " " + remoteSHA + "\n")
}

func draftAPI() *fakeAPI {
	return &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 404}
}

func TestBypassesAreClosed(t *testing.T) {
	id := synthID("mpqr")
	cases := map[string]func(t *testing.T) []byte{
		"a -diff file": func(t *testing.T) []byte {
			run := repoT(t)
			commitFile(t, run, ".gitattributes", "* -diff\n", "attrs")
			return refsFor("refs/heads/main", commitFile(t, run, "a.txt", "see "+id+"\n", "doc"), zero40)
		},
		"a file with a NUL byte": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/heads/main", commitFile(t, run, "a.bin", "\x00 "+id+"\n", "bin"), zero40)
		},
		"a path": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/heads/main", commitFile(t, run, id+".md", "x\n", "doc"), zero40)
		},
		"an added line that begins with ++": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/heads/main", commitFile(t, run, "a.txt", "++ "+id+"\n", "doc"), zero40)
		},
		"an annotated tag message": func(t *testing.T) []byte {
			run := repoT(t)
			run("-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "tag", "-a", "v1", "-m", "fix "+id)
			return refsFor("refs/tags/v1", run("rev-parse", "v1"), zero40)
		},
		"a ref name": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/heads/fix-"+strings.ToLower(id), run("rev-parse", "HEAD"), zero40)
		},
		"a remote tip unknown here": func(t *testing.T) []byte {
			run := repoT(t)
			sha := commitFile(t, run, "a.txt", "x\n", "fix "+id)
			return refsFor("refs/heads/main", sha, strings.Repeat("a", 40))
		},
	}
	for name, mk := range cases {
		refs := mk(t)
		f := draftAPI()
		if code, out := judge(t, f, pubURL, refs); code != 1 {
			t.Errorf("%s: code %d: %s", name, code, out)
		} else if strings.Contains(strings.ToLower(out), strings.ToLower(id)) {
			t.Errorf("%s: the id was printed", name)
		}
	}
}

func TestAnObjectThatIsNotHereIsLeftToGit(t *testing.T) {
	repoT(t)
	refs := refsFor("refs/heads/main", strings.Repeat("b", 40), zero40)
	f := &fakeAPI{err: os.ErrClosed}
	if code, out := judge(t, f, pubURL, refs); code != 0 || f.calls != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestGitFailingToListTheCommitsRefuses(t *testing.T) {
	run := repoT(t)
	commitFile(t, run, "a.txt", "x\n", "one")
	sha := commitFile(t, run, "a.txt", "y\n", "two")
	parent := run("rev-parse", "HEAD~1")
	if err := os.Remove(".git/objects/" + parent[:2] + "/" + parent[2:]); err != nil {
		t.Fatal(err)
	}
	f := &fakeAPI{err: os.ErrClosed}
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 || !strings.Contains(out, "git could not") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestCommitsAlreadyOnTheRemoteAreNotScanned(t *testing.T) {
	run := repoT(t)
	id := synthID("mpqr")
	sha := commitFile(t, run, "a.txt", "see "+id+"\n", "fix "+id)
	run("remote", "add", "origin", pubURL)
	run("update-ref", "refs/remotes/origin/main", sha)
	f := &fakeAPI{err: os.ErrClosed}
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 0 || f.calls != 0 {
		t.Fatalf("code %d calls %d: %s", code, f.calls, out)
	}
	// a later commit that REMOVES the id adds nothing to check
	sha2 := commitFile(t, run, "a.txt", "clean\n", "tidy")
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha2, sha)); code != 0 || f.calls != 0 {
		t.Fatalf("a removed id was judged: code %d: %s", code, out)
	}
}

// A remote with two push URLs: git updates refs/remotes/<name>/* after the
// first push, before the hook runs for the second, so those refs prove
// nothing about the URL being pushed to.
func TestARemoteWithTwoPushURLsIsStillScanned(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("remote", "add", "origin", "https://example.com/private.git")
	run("remote", "set-url", "--add", "--push", "origin", "https://example.com/private.git")
	run("remote", "set-url", "--add", "--push", "origin", pubURL)
	run("update-ref", "refs/remotes/origin/main", sha)
	f := draftAPI()
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestAPushURLThatDiffersFromTheFetchURLIsStillScanned(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("remote", "add", "origin", "https://example.com/private.git")
	run("remote", "set-url", "--push", "origin", pubURL)
	run("update-ref", "refs/remotes/origin/main", sha)
	f := draftAPI()
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 {
		t.Fatalf("code %d: %s", code, out)
	}
}

// The fetch URL is the pushed one but the push URL is another: only the
// push side tells.
func TestAFetchURLEqualToThePushedOneIsNotEnough(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	run("remote", "add", "origin", pubURL)
	run("remote", "set-url", "--push", "origin", "https://example.com/private.git")
	run("update-ref", "refs/remotes/origin/main", sha)
	f := draftAPI()
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestTheRemoteSHAIsStillExcludedWhenTrackingIsNotTrusted(t *testing.T) {
	run := repoT(t)
	id := synthID("mpqr")
	sha := commitFile(t, run, "a.txt", "see "+id+"\n", "fix "+id)
	run("remote", "add", "origin", "https://example.com/private.git")
	run("remote", "set-url", "--push", "origin", pubURL)
	f := &fakeAPI{err: os.ErrClosed}
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, sha)); code != 0 || f.calls != 0 {
		t.Fatalf("code %d calls %d: %s", code, f.calls, out)
	}
}

func TestTheLookupNamesTheRepositoryAndTheId(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	f := draftAPI()
	judge(t, f, "git@github.com:own/rep.git", refsFor("refs/heads/main", sha, zero40))
	want := []string{"/repos/own/rep", "/repos/own/rep/security-advisories/GHSA-mpqr-2345-cfgh", "/advisories/GHSA-mpqr-2345-cfgh"}
	if strings.Join(f.paths, " ") != strings.Join(want, " ") {
		t.Fatalf("paths %v, want %v", f.paths, want)
	}
}

func TestTooManyIdsIsRefusedWithoutLookingEachUp(t *testing.T) {
	run := repoT(t)
	const alpha = "cfghjmpqrvwx"
	var msg strings.Builder
	for i := 0; i < maxGHSAIds+1; i++ {
		msg.WriteString("GHSA-" + "22" + string(alpha[i%len(alpha)]) + string(alpha[i/len(alpha)]) + "-2345-cfgh\n")
	}
	sha := commitFile(t, run, "a.txt", "x\n", msg.String())
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: `{"state":"published"}`}
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 || !strings.Contains(out, "more than") {
		t.Fatalf("code %d: %s", code, out)
	}
	if f.calls > 1+maxGHSAIds {
		t.Fatalf("%d calls", f.calls)
	}
}
