package main

import (
	"bytes"
	"strings"
	"testing"
)

const (
	pa40a = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	pa40b = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// A local ref may hold spaces (git push origin 'HEAD@{0 seconds ago}:refs/heads/main'
// writes a line of six fields). The branch judge used to skip such a line, so
// the push landed on the default branch while a plain HEAD:refs/heads/main was
// refused.
func TestASpacedLocalRefIsStillRefusedOnTheDefaultBranch(t *testing.T) {
	t.Setenv("GITSAFE_ALLOW_DEFAULT_BRANCH", "")
	for _, local := range []string{
		"HEAD@{0 seconds ago}",
		"HEAD^{/a b}",
		"HEAD^{/fix it}",
		"a  b",
	} {
		t.Run(local, func(t *testing.T) {
			refs := local + " " + pa40a + " refs/heads/main " + pa40b + "\n"
			var out, errb bytes.Buffer
			code := run([]string{"origin", "https://example.invalid/x/y.git"}, strings.NewReader(refs), &out, &errb)
			if code != 1 {
				t.Fatalf("exit %d, want 1; stderr:\n%s", code, errb.String())
			}
			if !strings.Contains(errb.String(), "main") {
				t.Errorf("the refusal does not name main:\n%s", errb.String())
			}
		})
	}
}

// The branch judge is the only thing between a push and the default branch,
// so a line it cannot read is a refusal, never a skip.
func TestJudgeBranchesRefusesALineItCannotRead(t *testing.T) {
	t.Setenv("GITSAFE_ALLOW_DEFAULT_BRANCH", "")
	for name, refs := range map[string]string{
		"three fields":             "refs/heads/x " + pa40a + " refs/heads/main\n",
		"one word":                 "garbage\n",
		"empty remote sha":         "refs/heads/x " + pa40a + " refs/heads/main \n",
		"readable then unreadable": "refs/heads/x " + pa40a + " refs/heads/x " + pa40b + "\ngarbage\n",
	} {
		t.Run(name, func(t *testing.T) {
			var errb bytes.Buffer
			if code := judgeBranches([]string{"origin"}, []byte(refs), &errb); code != 1 {
				t.Fatalf("exit %d, want 1; stderr:\n%s", code, errb.String())
			}
			if !strings.Contains(errb.String(), "could not be read") {
				t.Errorf("the refusal does not say a line could not be read:\n%s", errb.String())
			}
		})
	}
}

// An ordinary push, a blank line and a spaced ref to a feature branch still pass.
func TestJudgeBranchesLetsAReadableFeaturePushThrough(t *testing.T) {
	t.Setenv("GITSAFE_ALLOW_DEFAULT_BRANCH", "")
	refs := "\nHEAD@{0 seconds ago} " + pa40a + " refs/heads/feature " + pa40b + "\n\n"
	var errb bytes.Buffer
	if code := judgeBranches([]string{"origin"}, []byte(refs), &errb); code != 0 {
		t.Fatalf("exit %d, want 0; stderr:\n%s", code, errb.String())
	}
}
