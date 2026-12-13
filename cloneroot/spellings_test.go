package cloneroot

import (
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/cloneroot/rows"
)

// Every spelling the adversarial review of #226 found is a row of
// internal/rows; cmd/guard-bash drives the same rows through the built binary
// with a payload that carries cwd.
func TestSpellingsRefused(t *testing.T) {
	for _, c := range rows.Refused {
		t.Run(c.Name, func(t *testing.T) {
			f := func() (f Finding) {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("panicked: %v", r)
					}
				}()
				return CheckIn(c.Cmd, home, c.Cwd)
			}()
			if !f.Found() {
				t.Fatalf("not refused (cwd %q): %s", c.Cwd, c.Cmd)
			}
		})
	}
}

func TestSpellingsAllowed(t *testing.T) {
	for _, c := range rows.Allowed {
		t.Run(c.Name, func(t *testing.T) {
			if f := CheckIn(c.Cmd, home, c.Cwd); f.Found() {
				t.Fatalf("refused (cwd %q) %q: %+v", c.Cwd, c.Cmd, f)
			}
		})
	}
}

// eval is read again at most maxDepth times: the bound is stated, not hidden.
func TestNestedReadingIsBounded(t *testing.T) {
	// The string, hidden from the outer scan by being the payload of nested.
	ls := "ls -d " + root + "/go-zpkg-*"
	c := &checker{home: home, root: root, rsegs: strings.Split(strings.TrimPrefix(root, "/"), "/"), vars: map[string]string{}}
	if !c.nested(ls).Found() {
		t.Error("a string at depth 0 must be read")
	}
	c.depth = maxDepth
	if f := c.nested(ls); !f.Found() || f.Rule != "bound" {
		t.Errorf("a string past the bound must be REFUSED as a bound, got %+v", f)
	}
}

// A relative cwd is not a place.
func TestRelativeCwdIsUnknown(t *testing.T) {
	if f := CheckIn("ls go-zpkg-*", home, "go-x"); f.Found() {
		t.Errorf("refused from a relative cwd: %+v", f)
	}
}

func TestExpandBraces(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{"a", "a"},
		{"a{b,c}d", "abd acd"},
		{"{a,}", "a "},
		{"{a}", "{a}"},
		{"x{a,b{c,d}}", "xa xbc xbd"},
		{"{{", "{{"},
		{"{a,b", "{a,b"},
		{"{a,b}{c,d}", "ac ad bc bd"},
	} {
		got, ok := expandBraces(c.in)
		if !ok || strings.Join(got, " ") != c.want {
			t.Errorf("expandBraces(%q) = %q, %v; want %q", c.in, got, ok, c.want)
		}
	}
	// 2^20 words: the bound is reached and REPORTED, never silently cut.
	if got, ok := expandBraces(strings.Repeat("{a,b}", 20)); ok || len(got) > maxWords {
		t.Errorf("an unbounded expansion: %d words, ok=%v", len(got), ok)
	}
}

func TestTokenize(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string // segments joined by |, words by space
	}{
		{`a b`, "a b"},
		{"a\\\nb", "ab"},
		{`a 'b c' "d e"`, "a b c d e"},
		{`a;b&&c||d|e`, "a|b|c|d|e"},
		{`x=$(y z)`, "x=$|(|y z|)"}, // a subshell is a ( and a ) segment
		{`echo $((2*3)) x`, "echo _ x"},
		{`a>b c`, "a c"},
		{`a 2>&1 c`, "a c"},
		{`a<(b) c`, "a|(|b|)|c"},
		{`a $'\'' b`, `a * b`}, // an escape inside $'…' is unknown: a wildcard
		{`"$(y z) w"`, "|y z|]| w"},
		{"\"`y z` w\"", "|y z|]| w"},
		{`a \$ "\$" "\q"`, `a $ $ \q`},
		{`a # b c`, "a"},
		{"a #b\nc", "a|c"},
		{`''`, ""},
		{`(a (b))`, "(|a|(|b|)|)"},
		{`"a $(b (c)) d"`, "a |b|c|]| d"},
		{"a 'b", "a b"},
		{"\"a\\\nb\"", "ab"},
	} {
		var segs []string
		for _, ws := range tokenize(c.in) {
			var vs []string
			for _, w := range ws {
				vs = append(vs, strings.NewReplacer(subshellOpen, "(", subshellClose, ")", cmdsubClose, "]").Replace(w.v))
			}
			segs = append(segs, strings.Join(vs, " "))
		}
		if got := strings.Join(segs, "|"); got != c.want {
			t.Errorf("tokenize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Linear in the input: each hostile shape below (up to a megabyte) finishes at
// once and does not panic. "wide braces" is ONE brace with 201 alternatives, under
// maxWords, so expandBraces runs to the end; "over the bound" is 4096 pairs
// (20 KiB), whose expansion exceeds the budget and is cut short.
func TestHostileInputIsBounded(t *testing.T) {
	for name, cmd := range map[string]string{
		"open braces":    "ls " + strings.Repeat("{", 1<<20),
		"open parens":    strings.Repeat("(", 1<<20),
		"open quotes":    strings.Repeat("\"$(", 1<<18),
		"nested bash -c": strings.Repeat("bash -c ", 1<<16),
		"many segments":  strings.Repeat("cd .. ; ", 1<<17),
		"many variables": strings.Repeat("A=/x B=/y ", 1<<16),
		"wide braces":    "ls {" + strings.Repeat("a,", 200) + "b}",
		"over the bound": "ls " + strings.Repeat("{a,b}", 1<<12),
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan any, 1)
			go func() {
				defer func() { done <- recover() }()
				CheckIn(cmd, home, root)
			}()
			select {
			case r := <-done:
				if r != nil {
					t.Fatalf("panicked: %v", r)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("not finished in 20 s: the input is not read in linear work")
			}
		})
	}
}
