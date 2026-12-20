package msgfile

import (
	"slices"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// This file sorts first in the package on purpose: some of the guards below keep
// the code after them from crashing, and without one of them a later test would
// end the run before any assertion said which guard is gone.

// noPanic runs f and reports a crash as a failure of what it was asked.
func noPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: crashed: %v", what, r)
		}
	}()
	f()
}

// TestQuotedPlainTakesOnePlainStringOnly holds both sides of every condition of
// quotedPlain on a double-quoted word.
func TestQuotedPlainTakesOnePlainStringOnly(t *testing.T) {
	for src, want := range map[string]bool{
		`"a b"`:   true,
		`'a b'`:   true,
		`""`:      false, // no part at all
		`"a$X"`:   false, // two parts, the first one plain
		`$"a b"`:  false, // a translated string
		`$'a b'`:  false,
		`"$X"`:    false, // one part that is not text
		`"$(id)"`: false,
		`a"b"`:    false,
	} {
		noPanic(t, src, func() {
			file, err := syntax.NewParser().Parse(strings.NewReader("x "+src), "")
			if err != nil {
				t.Fatalf("%s: %v", src, err)
			}
			word := file.Stmts[0].Cmd.(*syntax.CallExpr).Args[1]
			if got := quotedPlain(word); got != want {
				t.Errorf("quotedPlain(%s) = %v, want %v", src, got, want)
			}
		})
	}
}

// TestAWrapperWithNoCommandIsJudgedWhole: every word is a wrapper's, so the
// command is among the words xargs reads, or there is none.
func TestAWrapperWithNoCommandIsJudgedWhole(t *testing.T) {
	for cmd, refused := range map[string]bool{
		"xargs env <<< 'git commit -F M'": true,
		"xargs env <<< 'git status'":      false,
		"env":                             false,
		"env A=b":                         false,
	} {
		noPanic(t, cmd, func() {
			if f := Check(cmd, "/srv", "/home/u"); f.Found() != refused {
				t.Errorf("%s: refused %v, want %v (%s)", cmd, f.Found(), refused, f.Why)
			}
		})
	}
}

// TestAMessageIsKeptWhereACommandMayRunIt: the text after -m is dropped as prose,
// but not where a subcommand that runs a command, or an alias, may run it.
func TestAMessageIsKeptWhereACommandMayRunIt(t *testing.T) {
	const text = "git commit -F M"
	for _, c := range []struct {
		args []string
		kept bool
	}{
		{[]string{"commit", "-m", text}, false},
		{[]string{"rebase", "-m", text}, true},
		{[]string{"submodule", "foreach", "-m", text}, true},
		{[]string{"-c", "alias.c=!sh", "c", "-m", text}, true},
	} {
		if got := slices.Contains(withoutMessages(c.args), text); got != c.kept {
			t.Errorf("withoutMessages(%q) keeps the text: %v, want %v", c.args, got, c.kept)
		}
		if got := commitLater(c.args); got != c.kept {
			t.Errorf("commitLater(%q) = %v, want %v", c.args, got, c.kept)
		}
	}
	for cmd, refused := range map[string]bool{
		`"$G" commit -m "words with -F M"`:            false,
		`"$G" submodule foreach -m "words with -F M"`: true,
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() != refused {
			t.Errorf("%s: refused %v, want %v (%s)", cmd, f.Found(), refused, f.Why)
		}
	}
}

// TestOnlyAnOptionHoldsAnAttachedMessage: a word with no dash has no message in
// it, whatever letters it starts with.
func TestOnlyAnOptionHoldsAnAttachedMessage(t *testing.T) {
	for a, want := range map[string]string{
		"-mfix it":          "fix it",
		"-amfix it":         "fix it",
		"--message=fix it":  "fix it",
		"some words -F M":   "",
		"amend with -F M":   "",
		"-":                 "",
		"":                  "",
		"-Fm/x":             "",
		"-a":                "",
		"m":                 "",
		"--mess=words here": "",
	} {
		if got := attachedMessage(a); got != want {
			t.Errorf("attachedMessage(%q) = %q, want %q", a, got, want)
		}
	}
	// the words of an operand are read for an option, not dropped as a message.
	const cmd = `"$G" commit "some words -F M"`
	if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
		t.Errorf("%s: admitted", cmd)
	}
}

// TestAnUnreadSubcommandIsJudgedOnWhatFollows: a subcommand the text does not
// give may be commit, and a glob after it may be its file option.
func TestAnUnreadSubcommandIsJudgedOnWhatFollows(t *testing.T) {
	for cmd, refused := range map[string]bool{
		`git "$S" F*`:          true,
		`git "$S" a b`:         false,
		`git "$S" commit F*`:   true,
		`git "$S" commit fi* `: true,
		`git "$S" commit a`:    false,
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() != refused {
			t.Errorf("%s: refused %v, want %v (%s)", cmd, f.Found(), refused, f.Why)
		}
	}
}
