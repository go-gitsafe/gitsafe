package msgfile

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// ⛔ Round 4: the command is read by a real parser. Each of these shapes was
// missed by the text scanner that came before.
func TestParsedShapesAreRefused(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"apostrophe in a heredoc inside a substitution": "git commit -m \"$(cat <<'EOF'\nit's done\nEOF\n)\" && ghpr o/r create --body-file " + f,
		"paren and hash in a heredoc inside a subst":    "x=$(cat <<'EOF'\n) # it's\nEOF\n); git commit -F " + f,
		"dash heredoc inside a substitution":            "x=$(cat <<-EOF\n\tit's\n\tEOF\n); git commit -F " + f,
		"2>&1 before the command":                       "2>&1 git commit -F " + f,
		">&2 before the command":                        ">&2 git commit -F " + f,
		"redirection between git and its subcommand":    "git 2>/dev/null commit -F " + f,
		"redirection with a separate operand":           "git commit 2> /dev/null -F " + f,
		"bash fed by a heredoc":                         "bash <<'EOF'\ngit commit -F " + f + "\nEOF",
		"sh -s fed by an unquoted heredoc":              "sh -s <<EOF\ngit commit -F " + f + "\nEOF",
		"zsh fed by a here-string":                      "zsh <<<'git commit -F " + f + "'",
		"env -C moves the directory":                    "env -C " + root + " git commit -F m.txt",
		"env -C attached":                               "env -C" + root + " git commit -F m.txt",
		"env --chdir=":                                  "env --chdir=" + root + " git commit -F m.txt",
		"env --chdir separate":                          "env --chdir " + root + " git commit -F m.txt",
		"$PWD":                                          "cd " + root + " && git commit -F $PWD/m.txt",
		"${PWD}":                                        "cd " + root + " && git commit -F ${PWD}/m.txt",
		"ANSI-C quote with an escaped apostrophe":       "echo $'it\\'s'; git commit -F " + f,
		"arithmetic shift is not a heredoc":             "(( n = 1 << 2 )); git commit -F " + f,
		"function body":                                 "ci() { git commit -F " + f + "; }; ci",
		"case arm":                                      "case x in x) git commit -F " + f + " ;; esac",
		"loop body":                                     "for i in 1; do git commit -F " + f + "; done",
		"subshell after cd":                             "(cd " + root + "; git commit -F m.txt)",
		"not shell at all":                              "git commit -F <<",
		"an unclosed quote":                             "echo 'a; git commit -F " + f,
		// round 19 (allowlist): wrapped, relative or $PWD readers are refused
		// whatever directory they point at.
		"shell fed by a here-string of its own file": "bash <<<'git commit -F " + durable + "/.git/m.txt'",
		"env -C a durable directory":                 "env -C " + durable + " git commit -F m.txt",
		"$PWD in a durable directory":                "cd " + durable + " && git commit -F $PWD/m.txt",
	}, true)
	run(t, durable, home, map[string]string{
		"shell fed by a heredoc with no command":  "bash <<'EOF'\necho hi\nEOF",
		"heredoc in a substitution, own file":     "git commit -m \"$(cat <<'EOF'\nit's done\nEOF\n)\" -F " + durable + "/.git/m.txt",
		"redirection before an unrelated command": "2>&1 echo git commit -F " + f,
	}, false)
}

// wordOf parses `x <in>` and spells its second word.
func wordOf(t *testing.T, w *walker, in string) string {
	t.Helper()
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader("x "+in), "")
	if err != nil {
		t.Fatalf("%s: %v", in, err)
	}
	c := f.Stmts[0].Cmd.(*syntax.CallExpr)
	return w.word(c.Args[1], false)
}

// The pieces a word is made of.
func TestWordSpelling(t *testing.T) {
	w := &walker{dir: "/d", b: &budget{}}
	for in, want := range map[string]string{
		`a`:        "a",
		`'a b'`:    "a b",
		`"a b"`:    "a b",
		`a\ b`:     "a b",
		`"a\"b"`:   `a"b`,
		`"a\nb"`:   `a\nb`,
		`$'a\tb'`:  "a\tb",
		`$'a\'b'`:  "a'b",
		`$'a\eb'`:  "a\x1bb",
		`$HOME/x`:  "$HOME/x",
		`${HOME}`:  "${HOME}",
		`$PWD/x`:   "/d/x",
		`$OTHER`:   unknown,
		`$(x)`:     unknown,
		"`x`":      unknown,
		`$((1+2))`: unknown,
		`$'\x41'`:  "A",
	} {
		if got := wordOf(t, w, in); got != want {
			t.Errorf("word(%s) = %q, want %q", in, got, want)
		}
	}
	empty := &walker{b: &budget{}}
	if got := wordOf(t, empty, `$PWD`); got != unknown {
		t.Errorf("$PWD with no directory = %q", got)
	}
}

func TestEnvChdir(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"-C", "/a", "git"}, "/a"},
		{[]string{"-C/a", "git"}, "/a"},
		{[]string{"--chdir=/a", "git"}, "/a"},
		{[]string{"--chdir", "/a", "git"}, "/a"},
		{[]string{"-u", "X", "-C", "/a", "git"}, "/a"},
		{[]string{"--unset", "X", "--chdir=/a", "git"}, "/a"},
		{[]string{"-i", "A=1", "-C", "/a", "git"}, "/a"},
		{[]string{"git", "-C", "/a"}, ""},
		{[]string{"--", "-C", "/a"}, ""},
		{[]string{"-C"}, ""},
		{[]string{"-C", "/a", "-C", "/b", "git"}, "/b"},
		{nil, ""},
	} {
		if got := envChdir(c.in); got != c.want {
			t.Errorf("envChdir(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
