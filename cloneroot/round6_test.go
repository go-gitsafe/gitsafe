package cloneroot

import "testing"

// Round 6 of #226. The CI gate `covblocks` refused five uncovered blocks: four
// in shellScript (the option grammar of `bash -c`) and one in matchesRoot (a
// segment holding an expansion). Each row below asserts the PROPERTY the block
// carries — what the hook decides — through CheckIn, with the paired control
// that fails when the block is gone.

// `bash [options] -c [options] 'cmd'`: the script is the first operand once an
// option cluster holds a `c`, and bash's option grammar decides which word that
// is (bash manual, Invoking Bash). Reading the wrong word either inspects a
// file name as if it were code, or lets real code through unread.
func TestTheScriptOfAShellIsTheWordBashWouldRun(t *testing.T) {
	// a listing of the clone root, the thing the rule refuses
	bad := "ls -d " + root + "/go-*"
	for _, c := range []struct {
		name, cmd string
		refused   bool
	}{
		// `--` ends the options. Without a `c` among them the next word is a
		// script FILE: its name is not code, and bash never reads it as such.
		{"-- without c, the word is a file name", "bash -- '" + bad + "'", false},
		{"-c then --, the word is the script", "bash -c -- '" + bad + "'", true},

		// `-o`/`+o`/`-O`/`+O`, `--rcfile` and `--init-file` take their value
		// from the NEXT word. Counting that value as an operand would stop the
		// walk before `-c` and leave the script unread.
		{"-o takes its value", "bash -o errexit -c '" + bad + "'", true},
		{"+o takes its value", "bash +o posix -c '" + bad + "'", true},
		{"-O takes its value", "bash -O extglob -c '" + bad + "'", true},
		{"+O takes its value", "bash +O nullglob -c '" + bad + "'", true},
		{"--rcfile takes its value", "bash --rcfile /dev/null -c '" + bad + "'", true},
		{"--init-file takes its value", "bash --init-file /dev/null -c '" + bad + "'", true},

		// A long option is a long option, never a cluster of letters: `--norc`
		// holds a `c` but it is not `-c`, so it must not make the next word a
		// script.
		{"--norc is not -c", "bash --norc '" + bad + "'", false},
		{"--norc, then -c", "bash --norc -c '" + bad + "'", true},
		{"--noprofile is not -c", "bash --noprofile '" + bad + "'", false},

		// A cluster ending in o/O takes its value from the next word too, and
		// the same cluster can carry the `c`.
		{"-co takes its value", "bash -co errexit '" + bad + "'", true},
		{"-cO takes its value", "bash -cO extglob '" + bad + "'", true},
		{"-o alone is no script", "bash -o errexit '" + bad + "'", false},

		// the spellings already in use, kept as the floor
		{"plain -c", "bash -c '" + bad + "'", true},
		{"sh -c", "sh -c '" + bad + "'", true},
		{"a file name, no options", "bash script.sh", false},
	} {
		if f := CheckIn(c.cmd, home, ""); f.Found() != c.refused {
			t.Errorf("%s: %+v, refused want %v\n  %q", c.name, f, c.refused, trunc(c.cmd))
		}
	}
}

// A path segment that holds a PARAMETER (`$USER`, `${USER}`) is UNKNOWN: it may
// be anything, so it may be the root's segment too. Comparing it as a literal
// makes it a mismatch, and a mismatch is an ALLOW — the escape is one variable
// away. A command substitution is NOT covered here: it ends the segment, so the
// path never reaches this comparison as one word
// (TestACommandSubstitutionInAPathIsNotSeenYet, #231).
func TestASegmentWithAnExpansionIsUnknownNotAMismatch(t *testing.T) {
	for _, c := range []struct {
		name, cmd string
		refused   bool
	}{
		{"a variable where the root has a literal", "find /Users/$USER/Documents/VCS/GIT/localhost -name x", true},
		{"braced", "find /Users/${USER}/Documents/VCS/GIT/localhost -name x", true},
		{"text around the expansion", "find /Users/some$X/Documents/VCS/GIT/localhost -name x", true},
		{"the root itself", "find " + root + " -name x", true},
		{"a literal that is not the root", "find /Users/other/Documents/VCS/GIT/localhost -name x", false},
		{"fd, the same shape", "fd -t d . /Users/$USER/Documents/VCS/GIT/localhost", true},
	} {
		if f := CheckIn(c.cmd, home, ""); f.Found() != c.refused {
			t.Errorf("%s: %+v, refused want %v\n  %q", c.name, f, c.refused, trunc(c.cmd))
		}
	}
}
