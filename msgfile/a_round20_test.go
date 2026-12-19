package msgfile

import "testing"

// The text of an alias that names git is a reader token on its own: the
// subcommand may come with the use (alias g=git, then g commit -F M). Outside an
// alias, git counts only before a subcommand that reads a message file.
func TestAliasToGitAloneIsAReaderToken(t *testing.T) {
	for _, c := range []struct {
		args   []string
		strict bool
		want   bool
	}{
		{[]string{"g=git"}, true, true},
		{[]string{"g=git status"}, true, true},
		{[]string{"g=ls"}, true, false},
		{[]string{"git", "status", "F"}, false, false},
		{[]string{"git", "commit", "-F", "M"}, false, true},
	} {
		if got := elsewhere(c.args, c.strict); got != c.want {
			t.Errorf("elsewhere(%q, %v) = %v, want %v", c.args, c.strict, got, c.want)
		}
	}
}

// git tag and git commit have their own short options: one that only the other
// subcommand has is unknown.
func TestShortOptionsBelongToTheirSubcommand(t *testing.T) {
	for _, c := range []struct {
		sub, opt string
		unknown  bool
	}{
		{"tag", "-d", false},
		{"tag", "-f", false},
		{"tag", "-l", false},
		{"tag", "-C", true},
		{"tag", "-q", true},
		{"commit", "-q", false},
		{"commit", "-C", false},
		{"commit", "-d", true},
		{"commit", "-f", true},
	} {
		if got := unknownShort(c.sub, c.opt); got != c.unknown {
			t.Errorf("unknownShort(%q, %q) = %v, want %v", c.sub, c.opt, got, c.unknown)
		}
	}
}
