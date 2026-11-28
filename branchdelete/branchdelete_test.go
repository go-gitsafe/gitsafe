package branchdelete

import "testing"

func TestSpellings(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"origin", "--delete", "topic"}, true},
		{[]string{"--delete", "origin", "topic"}, true},
		{[]string{"-d", "origin", "topic"}, true},
		{[]string{"-fd", "origin", "topic"}, true},
		{[]string{"origin", ":topic"}, true},
		{[]string{"origin", "+:topic"}, true},
		{[]string{"origin", "main"}, false},
		{[]string{"-u", "origin", "topic"}, false},
		{[]string{"--dry-run", "origin", "topic"}, false},
		{[]string{"--force-with-lease", "origin", "topic"}, false},
		{[]string{"--push-option=d", "origin", "topic"}, false},
		{[]string{"origin", "topic:topic"}, false},
		{[]string{"-"}, false},
		{nil, false},
	} {
		if got := Spells(tc.args); got != tc.want {
			t.Errorf("Spells(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestBranch(t *testing.T) {
	if !Branch("refs/heads/x") || Branch("refs/tags/v1") || Branch("refs/pull/1/head") {
		t.Fatal("only refs/heads/ is a branch")
	}
}
