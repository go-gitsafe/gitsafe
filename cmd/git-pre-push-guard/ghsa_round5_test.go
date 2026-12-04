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

// realPush pushes refspec to a fresh bare repository through a capture hook and
// returns the bytes git wrote to the pre-push hook's stdin.
func realPush(t *testing.T, run func(...string) string, refspec ...string) []byte {
	t.Helper()
	bare, hooks := t.TempDir(), t.TempDir()
	capture := filepath.Join(t.TempDir(), "stdin")
	if out, err := exec.Command("git", "init", "-q", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\ncat > '"+capture+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(append([]string{"-c", "core.hooksPath=" + hooks, "push", "-q", bare}, refspec...)...)
	b, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// git splits the line on the ASCII space only; a Unicode space inside a ref
// name must not shift the fields and let the push through unjudged.
func TestAUnicodeSpaceInARefNameIsJudged(t *testing.T) {
	for name, sp := range map[string]string{"nbsp": " ", "nel": "\u0085", "ideographic": "　"} {
		t.Run(name, func(t *testing.T) {
			run := repoT(t)
			commitFile(t, run, "a.txt", "a\n", "fix "+synthID("mpqr"))
			refs := realPush(t, run, "HEAD:refs/heads/x"+sp+"y")
			if c, out := remoteJudge(t, "origin", refs); c != 1 || !strings.Contains(out, "security advisory") {
				t.Errorf("unicode space %s: %d %s", name, c, out)
			}
		})
	}
}

func TestAnEmptyFieldIsUnreadable(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	for name, refs := range map[string]string{
		"empty remote sha": "HEAD " + sha + " refs/heads/t \n",
		"empty ref":        "HEAD " + sha + "  " + zero40 + "\n",
		"empty local sha":  "HEAD  refs/heads/t " + zero40 + "\n",
	} {
		if c, out := remoteJudge(t, "origin", []byte(refs)); c != 1 {
			t.Errorf("%s: %d %s", name, c, out)
		}
	}
}

func TestOddGitHubPathsRefuse(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	old := ghsaAPI
	ghsaAPI = draftAPI().get
	t.Cleanup(func() { ghsaAPI = old })
	for _, u := range []string{
		"https://github.com/o//r.git", "https://github.com/o/./r",
		"https://github.com/o/x/../r", "git@github.com:o//r.git", "ssh://git@github.com/o//r",
	} {
		var b bytes.Buffer
		if c := judgeGHSA([]string{"origin", u}, refsFor("refs/heads/t", sha, zero40), &b); c != 1 {
			t.Errorf("%s: %d %s", u, c, b.String())
		}
	}
	// A non-GitHub remote is still not this guard's business.
	var b bytes.Buffer
	if c := judgeGHSA([]string{"origin", "https://example.org/o//r"}, refsFor("refs/heads/t", sha, zero40), &b); c != 0 {
		t.Errorf("non-GitHub remote judged: %d %s", c, b.String())
	}
}

func TestUnparsableGitHubSpellingsRefuse(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	old := ghsaAPI
	ghsaAPI = draftAPI().get
	t.Cleanup(func() { ghsaAPI = old })
	for _, u := range []string{
		"git::https://github.com/o//r", "https://%67ithub.com/o/r", "https://us^er@github.com/o/r",
		"https://[github.com/o/r",
	} {
		var b bytes.Buffer
		if c := judgeGHSA([]string{"origin", u}, refsFor("refs/heads/t", sha, zero40), &b); c != 1 {
			t.Errorf("%s: %d %s", u, c, b.String())
		}
	}
	var b bytes.Buffer
	if c := judgeGHSA([]string{"origin", "https://example.org/github/r"}, refsFor("refs/heads/t", sha, zero40), &b); c != 0 {
		t.Errorf("a path naming github on another host was judged: %d %s", c, b.String())
	}
}

// Only the value 1 is the escape: 0, false and no must not switch the judge off.
func TestOnlyOneIsTheEscape(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "fix "+synthID("mpqr"))
	for _, v := range []string{"0", "false", "no"} {
		t.Setenv(ghsaEscape, v)
		if c, out := remoteJudge(t, "origin", refsFor("refs/heads/t", sha, zero40)); c != 1 {
			t.Errorf("%s=%s: %d %s", ghsaEscape, v, c, out)
		}
	}
}

func TestAnUnreadableObjectRefuses(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	t.Setenv("PATH", t.TempDir()) // git cannot be started
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/t", sha, zero40)); c != 1 {
		t.Errorf("git cannot run: %d %s", c, out)
	}
}

// git killed by a signal is an ExitError with code -1: not "no such object".
func TestAKilledGitRefuses(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nkill -9 $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/t", sha, zero40)); c != 1 {
		t.Errorf("git killed: %d %s", c, out)
	}
}

// A clean push through a remote-helper spelling of a GitHub URL is judged, not
// refused for being unreadable.
func TestAHelperSpellingOfAGitHubURLIsRead(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "doc")
	old := ghsaAPI
	ghsaAPI = draftAPI().get
	t.Cleanup(func() { ghsaAPI = old })
	var b bytes.Buffer
	if c := judgeGHSA([]string{"origin", "git::https://github.com/o/r"}, refsFor("refs/heads/t", sha, zero40), &b); c != 0 {
		t.Errorf("clean helper-spelled push: %d %s", c, b.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestAnUnreadableStdinRefuses(t *testing.T) {
	var out, errb bytes.Buffer
	if c := run([]string{"origin", pubURL}, failingReader{}, &out, &errb); c != 1 || !strings.Contains(errb.String(), "could not be read") {
		t.Errorf("stdin error: %d %s", c, errb.String())
	}
}

// Deleting a branch named after an id is refused too (the name is the leak);
// the documented way to clean up an already leaked name is the escape.
func TestDeletingALeakedNameNeedsTheEscape(t *testing.T) {
	id := strings.ToLower(synthID("mpqr"))
	refs := []byte(zero40 + " " + zero40 + " refs/heads/" + id + " " + strings.Repeat("a", 40) + "\n")
	if c, out := remoteJudge(t, "origin", refs); c != 1 || strings.Contains(strings.ToLower(out), id) {
		t.Fatalf("deletion: %d %s", c, out)
	}
	t.Setenv(ghsaEscape, "1")
	if c, out := remoteJudge(t, "origin", refs); c != 0 {
		t.Errorf("deletion with the escape: %d %s", c, out)
	}
}
