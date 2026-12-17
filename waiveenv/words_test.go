package waiveenv

import (
	"reflect"
	"testing"
)

func TestAnsiCQuotingIsDecodedLikeBash(t *testing.T) {
	for _, r := range []struct{ in, want string }{
		{`$'abc'`, "abc"},
		{`$'\x2d\x2dx'`, "--x"},
		{`$'\x2D'`, "-"},
		{`$'\055\55'`, "--"},
		{`$'\u002d\U0000002d'`, "--"},
		{`$'a\tb\nc'`, "a\tb\nc"},
		{`$'\a\b\e\E\f\r\v'`, "\a\b\x1b\x1b\f\r\v"},
		{`$'it\'s'`, "it's"},
		{`$'\\q\"\?'`, `\q"?`},
		{`$'\cA'`, "\x01"},
		{`$'\q'`, `\q`},
		{`$'\xZ'`, `\xZ`},
		{`$'a\x00b'`, "a"},
		{`--no-$'review'`, "--no-review"},
		{`$"--x"`, "--x"},
	} {
		got := Commands("echo " + r.in)
		if len(got) != 1 || len(got[0]) != 2 || got[0][1] != r.want {
			t.Errorf("%s: got %q, want %q", r.in, got, r.want)
		}
	}
}

func TestAnInsideSubstitutionOfDoubleQuotesIsACommandOfItsOwn(t *testing.T) {
	got := Commands(`echo "$(echo "a b" ; ghmerge x)" y`)
	found := false
	for _, ws := range got {
		if len(ws) == 2 && ws[0] == "ghmerge" && ws[1] == "x" {
			found = true
		}
	}
	if !found {
		t.Errorf("the substitution was not split out: %q", got)
	}
	got = Commands("echo \"`ghmerge x`\"")
	if !reflect.DeepEqual(got[len(got)-1], []string{"ghmerge", "x"}) {
		t.Errorf("the backtick substitution was not split out: %q", got)
	}
	for _, cmd := range []string{
		`echo "$(echo "a" ; NEWGATE_SKIP=1 gitpush o t)"`,
		"echo \"`NEWGATE_SKIP=1 gitpush o t`\"",
		`echo "${v:-$(NEWGATE_WAIVE=1 gitpush o t)}"`,
		`echo "$(echo ")" ; NEWGATE_SKIP=1 gitpush o t)"`,
	} {
		if !Check(cmd).Found() {
			t.Errorf("not refused: %q", cmd)
		}
	}
	for _, cmd := range []string{`echo "$(date)" y`, `echo "$(echo ")")"`, "echo \"`date`\""} {
		if Check(cmd).Found() {
			t.Errorf("refused: %q", cmd)
		}
	}
}

func TestASubstitutionIsCutAtItsOwnClosingParenthesis(t *testing.T) {
	got := Commands(`echo "$(a $(b) c)" d`)
	if len(got) == 0 || !reflect.DeepEqual(got[0], []string{"echo", "$(a $(b) c)", "d"}) {
		t.Errorf("words = %q", got)
	}
	if !hasCommand(got, []string{"c"}) {
		t.Errorf("the outer body was cut at the inner parenthesis: %q", got)
	}
}

func hasCommand(all [][]string, want []string) bool {
	for _, c := range all {
		if reflect.DeepEqual(c, want) {
			return true
		}
	}
	return false
}

func TestASubstitutionBodyIsReadAsTyped(t *testing.T) {
	// Inside $( ) a backslash pair stays a backslash pair for the inner parse;
	// inside backticks it is first reduced.
	if got := Commands(`echo "$(echo a\\b)"`); !hasCommand(got, []string{"echo", `a\b`}) {
		t.Errorf("dollar-paren body: %q", got)
	}
	// An unterminated substitution keeps its last character.
	if got := Commands(`echo "$(ghmerge x`); !hasCommand(got, []string{"ghmerge", "x"}) {
		t.Errorf("unterminated dollar-paren: %q", got)
	}
	if got := Commands("echo \"`ghmerge x"); !hasCommand(got, []string{"ghmerge", "x"}) {
		t.Errorf("unterminated backtick: %q", got)
	}
}

func TestNestedQuotingInsideASubstitutionIsSkippedWhole(t *testing.T) {
	for _, r := range []struct {
		in   string
		want []string
	}{
		// a quote, an escape, a nested substitution and a backtick inside the
		// double quotes that sit inside the outer substitution
		{`echo "$(echo "a\"b" "$(echo c)" "` + "`echo d`" + `" ; ghmerge x)" y`, []string{"ghmerge", "x"}},
		// a single-quoted close parenthesis and a backtick inside the body
		{`echo "$(echo ')' ` + "`echo e`" + ` ; ghmerge x)" y`, []string{"ghmerge", "x"}},
		// an escaped backtick inside backticks, then the closing one
		{"echo \"`echo \\`e\\` ; ghmerge x`\" y", []string{"ghmerge", "x"}},
		// the reduction of an escaped backslash, dollar and backtick in backticks
		{"echo \"`echo a\\\\b \\$c \\`d`\"", []string{"echo", "ab", "$c"}},
	} {
		if got := Commands(r.in); !hasCommand(got, r.want) {
			t.Errorf("%s: want a command %q in %q", r.in, r.want, got)
		}
	}
	if got := Commands(`$'\uZ' $'\UZ'`); len(got) != 1 || got[0][0] != `\uZ` || got[0][1] != `\UZ` {
		t.Errorf("an escape without digits keeps its backslash: %q", got)
	}
}

func TestABackslashNewlineIsRemovedLikeBash(t *testing.T) {
	for _, r := range []struct{ in, want string }{
		{"--no-\\\nreview", "--no-review"},
		{"\\\n--no-review", "--no-review"},
		{"--no-review\\\n", "--no-review"},
		{"\"--no-\\\nreview\"", "--no-review"},
	} {
		got := Commands("echo " + r.in)
		if len(got) != 1 || len(got[0]) != 2 || got[0][1] != r.want {
			t.Errorf("%q: got %q, want %q", r.in, got, r.want)
		}
	}
	if !Check("env NEWGATE_\\\nSKIP=1 gitpush o t").Found() {
		t.Error("a continuation inside a waiver name was not removed")
	}
}

func TestWordsSayWhatBashExpands(t *testing.T) {
	for _, r := range []struct {
		in      string
		expands bool
	}{
		{`$x`, true}, {`"$x"`, true}, {`"${a[@]}"`, true}, {`"$(c)"`, true},
		{"\"`c`\"", true}, {`a$b`, true}, {`'$x'`, false}, {`\$x`, false},
		{`"\$x"`, false}, {`plain`, false}, {`$'x'`, false}, {`"a b"`, false},
	} {
		ws := Words("p " + r.in)
		if len(ws) == 0 || len(ws[0]) < 2 || ws[0][1].Expands != r.expands {
			t.Errorf("%s: Words = %+v, want Expands %v", r.in, ws, r.expands)
		}
	}
}

// A glob character or a brace list written unquoted is rewritten by the shell,
// and the same text quoted or escaped is not; a descriptor duplication keeps its
// & and does not end the command.
func TestWordsSayWhatTheShellRewrites(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{`a*`, true}, {`a?`, true}, {`a[b]`, true}, {`{a,b}`, true}, {`{1..3}`, true}, {`a$b`, true},
		{`'a*'`, false}, {`"a?"`, false}, {`a\*`, false}, {`[`, false}, {`[[`, false}, {`{`, false}, {`{a}`, false}, {`a.b`, false}, {`.`, false}, {`..`, false},
	} {
		ws := Words(c.in)
		if len(ws) != 1 || len(ws[0]) != 1 || ws[0][0].Expands != c.want {
			t.Errorf("Words(%q) = %+v, want Expands=%v", c.in, ws, c.want)
		}
	}
	for _, c := range []struct {
		in   string
		want []string
	}{
		{`a 2>&1 b`, []string{"a", "2>&1", "b"}},
		{`a >&2 b`, []string{"a", ">&2", "b"}},
		{`a &>f b`, []string{"a", "&>f", "b"}},
		{`a && b`, nil},
		{`a & b`, nil},
	} {
		if c.want == nil {
			if got := Words(c.in); len(got) != 2 {
				t.Errorf("Words(%q) = %+v, want two commands", c.in, got)
			}
			continue
		}
		if got := Commands(c.in); len(got) != 1 || !reflect.DeepEqual(got[0], c.want) {
			t.Errorf("Commands(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
