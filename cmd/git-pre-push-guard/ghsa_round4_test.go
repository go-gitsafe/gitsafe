package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

// truncateLoose halves a loose object so that `cat-file -t` still answers and
// `cat-file -p` fails: a read that fails after the type was known.
func truncateLoose(t *testing.T, sha string) {
	t.Helper()
	p := ".git/objects/" + sha[:2] + "/" + sha[2:]
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b[:len(b)/2], 0o444); err != nil {
		t.Fatal(err)
	}
}

const longBody = "random-ish content line that is long enough to compress poorly 0123456789\n"

// The judge runs before every other one: a gitlink path named after the id is
// refused by judgeGitlinks, which would print the path, and so the id.
func TestNoEarlierJudgeEchoesTheId(t *testing.T) {
	id := synthID("mpqr")
	run := repoT(t)
	base := run("rev-parse", "HEAD")
	run("update-index", "--add", "--cacheinfo", "160000,"+base+",vendor/"+strings.ToLower(id))
	run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "x")
	refs := refsFor("refs/heads/topic", run("rev-parse", "HEAD"), zero40)
	oldAPI, oldBudget := ghsaAPI, judgeBudget
	ghsaAPI = draftAPI().get
	judgeBudget = func([]string, []byte, io.Writer, io.Writer) int { return 0 }
	t.Cleanup(func() { ghsaAPI, judgeBudget = oldAPI, oldBudget })
	var out, errb bytes.Buffer
	code := run2(refs, &out, &errb)
	if code != 1 || strings.Contains(strings.ToLower(errb.String()), strings.ToLower(id)) {
		t.Fatalf("code %d, id printed: %s", code, errb.String())
	}
}

func run2(refs []byte, out, errb *bytes.Buffer) int {
	return run([]string{"origin", pubURL}, bytes.NewReader(refs), out, errb)
}

// Each of the three reads below fails AFTER git named the object, with no other
// failure to refuse the push: only the branch that records the failure can.
func TestUnreadableDiffRefuses(t *testing.T) {
	run := repoT(t)
	old := run("rev-parse", "HEAD")
	sha := commitFile(t, run, "probe.txt", "unique probe content\n", "clean")
	blob := run("rev-parse", sha+":probe.txt")
	if err := os.Remove(".git/objects/" + blob[:2] + "/" + blob[2:]); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove("probe.txt"); err != nil {
		t.Fatal(err)
	}
	if c, out := remoteJudge(t, "origin", refsFor("refs/heads/main", sha, old)); c != 1 || !strings.Contains(out, "git could not") {
		t.Errorf("unreadable diff: %d %s", c, out)
	}
}

func TestTruncatedTaggedBlobRefuses(t *testing.T) {
	run := repoT(t)
	if err := os.WriteFile("big.txt", []byte(strings.Repeat(longBody, 400)), 0o644); err != nil {
		t.Fatal(err)
	}
	blob := run("hash-object", "-w", "big.txt")
	truncateLoose(t, blob)
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/b", blob, zero40)); c != 1 || !strings.Contains(out, "git could not") {
		t.Errorf("truncated tagged blob: %d %s", c, out)
	}
}

func TestTruncatedBlobUnderATaggedTreeRefuses(t *testing.T) {
	run := repoT(t)
	commitFile(t, run, "big.txt", strings.Repeat(longBody, 400), "clean")
	tree := run("rev-parse", "HEAD^{tree}")
	truncateLoose(t, run("rev-parse", "HEAD:big.txt"))
	if c, out := remoteJudge(t, "origin", refsFor("refs/tags/tr", tree, zero40)); c != 1 || !strings.Contains(out, "git could not") {
		t.Errorf("truncated blob under a tagged tree: %d %s", c, out)
	}
}

// git writes six fields for `git push origin "HEAD@{0 seconds ago}:refs/heads/x"`;
// protect.Parse would skip such a line; the judge reads it with ParseAll.
func TestALocalRefWithSpacesIsJudged(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "a\n", "fix "+synthID("mpqr"))
	refs := []byte("HEAD@{0 seconds ago} " + sha + " refs/heads/topic " + zero40 + "\n")
	if c, out := remoteJudge(t, "origin", refs); c != 1 || !strings.Contains(out, "security advisory") {
		t.Errorf("six-field line: %d %s", c, out)
	}
}

// A deletion publishes a ref name, and the name can carry the id.
func TestADeletionNamedAfterAnIdIsRefused(t *testing.T) {
	id := synthID("mpqr")
	repoT(t)
	refs := []byte("(delete) " + zero40 + " refs/heads/" + strings.ToLower(id) + " " + strings.Repeat("1", 40) + "\n")
	c, out := remoteJudge(t, "origin", refs)
	if c != 1 || !strings.Contains(out, "security advisory") || strings.Contains(strings.ToLower(out), strings.ToLower(id)) {
		t.Errorf("deletion: %d %s", c, out)
	}
}

func TestAnUnreadableUpdateLineRefuses(t *testing.T) {
	repoT(t)
	for name, refs := range map[string][]byte{
		"too few fields": []byte("refs/heads/a " + zero40 + " refs/heads/a\n"),
		"overlong line":  []byte(strings.Repeat("x", 17<<20) + "\n"),
	} {
		if c, out := remoteJudge(t, "origin", refs); c != 1 || !strings.Contains(out, "git could not") {
			t.Errorf("%s: %d %.200s", name, c, out)
		}
	}
	// blank lines are not an error
	if c, out := remoteJudge(t, "origin", []byte("\n\n")); c != 0 {
		t.Errorf("blank lines: %d %s", c, out)
	}
}
