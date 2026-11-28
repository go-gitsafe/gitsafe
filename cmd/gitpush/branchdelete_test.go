package main

import (
	"os"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/branchdelete"
)

// gitpush refuses before it asks git anything, so no network is touched.
func TestGitpushRefusesEverySpellingOfABranchDelete(t *testing.T) {
	t.Setenv(branchdelete.Escape, "")
	for _, args := range [][]string{
		{"origin", "--delete", "topic"},
		{"--delete", "origin", "topic"},
		{"-d", "origin", "topic"},
		{"-fd", "origin", "topic"},
		{"origin", ":topic"},
		{"origin", "+:topic"},
	} {
		out, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		errf, err := os.CreateTemp(t.TempDir(), "err")
		if err != nil {
			t.Fatal(err)
		}
		code := run(args, out, errf)
		b, err := os.ReadFile(errf.Name())
		if err != nil {
			t.Fatal(err)
		}
		if code != 1 || !strings.Contains(string(b), "ghbranch owner/repo delete") {
			t.Errorf("gitpush %q: code=%d stderr=%q, want a refusal naming ghbranch", args, code, b)
		}
	}
}
