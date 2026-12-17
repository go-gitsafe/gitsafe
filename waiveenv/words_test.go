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
