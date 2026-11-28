package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/branchdelete"
)

const (
	zero40 = "0000000000000000000000000000000000000000"
	sha40  = "1111111111111111111111111111111111111111"
)

func pushRefs(t *testing.T, lines string, env string) (int, string) {
	t.Helper()
	t.Setenv(branchdelete.Escape, env)
	var out, errb bytes.Buffer
	code := run([]string{"origin", "https://github.com/o/r.git"}, strings.NewReader(lines), &out, &errb)
	return code, errb.String()
}

// Whatever spelling asked for it, git sends the same thing to the hook: a ref
// update whose new sha is zero. That is what is refused.
func TestADeletedBranchIsRefusedWhateverTheSpelling(t *testing.T) {
	for _, tc := range []struct{ name, line string }{
		{"--delete", "(delete) " + zero40 + " refs/heads/topic " + sha40 + "\n"},
		{"-d", "(delete) " + zero40 + " refs/heads/ab/none " + sha40 + "\n"},
		{":topic", "(delete) " + zero40 + " refs/heads/topic " + sha40 + "\n"},
		{"--prune among others", "refs/heads/x " + sha40 + " refs/heads/x " + sha40 + "\n(delete) " + zero40 + " refs/heads/gone " + sha40 + "\n"},
	} {
		code, msg := pushRefs(t, tc.line, "")
		if code == 0 || !strings.Contains(msg, "ghbranch owner/repo delete") || !strings.Contains(msg, "refusing to delete") {
			t.Errorf("%s: code=%d msg=%q, want a refusal naming ghbranch", tc.name, code, msg)
		}
	}
}

func TestOnlyBranchesAreRefusedNotTagsOrPushes(t *testing.T) {
	for _, line := range []string{
		"(delete) " + zero40 + " refs/tags/v1.0.0 " + sha40 + "\n",
		"refs/heads/topic " + sha40 + " refs/heads/topic " + zero40 + "\n",
		"",
	} {
		if code, msg := pushRefs(t, line, ""); code != 0 {
			t.Errorf("%q: code=%d msg=%q, want it let through", line, code, msg)
		}
	}
}

func TestTheBranchDeleteEscapeIsAnAct(t *testing.T) {
	line := "(delete) " + zero40 + " refs/heads/topic " + sha40 + "\n"
	if code, msg := pushRefs(t, line, "1"); code != 0 {
		t.Fatalf("with the escape: code=%d msg=%q", code, msg)
	}
}
