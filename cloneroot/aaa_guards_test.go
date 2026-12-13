package cloneroot

import (
	"reflect"
	"strings"
	"testing"
)

// These tests assert the VALUE on both sides of a guard, so that deleting the
// guard changes an assertion and not only an allocation count or a crash.

// safely runs f and reports a panic as a failure of the assertion, not as a
// crash of the whole test binary.
func safely(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: panicked: %v", what, r)
		}
	}()
	f()
}

func testChecker(cwd string) *checker {
	c := &checker{home: home, root: root, vars: map[string]string{}, bud: &cmdBudget{}, cwd: cwd}
	c.rsegs = strings.Split(strings.TrimPrefix(root, "/"), "/")
	return c
}

// nestedDefault is `${A:-${A:-…x…}}` nested k levels deep.
func nestedDefault(k int) string {
	return strings.Repeat("${A:-", k) + "x" + strings.Repeat("}", k)
}

// The first check of the huge-sequence test is cheap, so a deleted bound fails
// here by assertion instead of hanging on the 2^64 loop below it.
func TestSequenceBoundIsExactlyMaxWords(t *testing.T) {
	if els, ok := sequence("1..256"); !ok || len(els) != maxWords {
		t.Fatalf("sequence(1..256): %d words, ok=%v; want exactly %d", len(els), ok, maxWords)
	}
	if els, ok := sequence("1..257"); !ok || els != nil {
		t.Fatalf("sequence(1..257): %d words, ok=%v; want the bound (nil, true)", len(els), ok)
	}
	if els, ok := sequence("1..100000"); !ok || els != nil {
		t.Fatalf("sequence(1..100000): %d words, ok=%v; want the bound (nil, true)", len(els), ok)
	}
}

// Run before any test that could crash on the same input: a deleted guard
// must fail an assertion here, not panic in a later test.
func TestShortInputsHaveValues(t *testing.T) {
	for _, c := range []struct {
		body  string
		isSeq bool
	}{{"", false}, {"x", false}, {"1..2..3..4", false}, {"1..x", false}, {"ab..cd", false}, {"1..3", true}, {"a..c", true}} {
		safely(t, "sequence "+c.body, func() {
			if _, isSeq := sequence(c.body); isSeq != c.isSeq {
				t.Errorf("sequence(%q) isSeq=%v; want %v", c.body, isSeq, c.isSeq)
			}
		})
	}
	safely(t, "expandBraces(abc)", func() {
		if got, ok := expandBraces("abc"); !ok || !reflect.DeepEqual(got, []string{"abc"}) {
			t.Errorf("expandBraces(abc) = %q, %v", got, ok)
		}
	})
	c := testChecker("")
	for abs, want := range map[string]string{"/Users": "", "/": "", root: "", root + "/go-a/x": "go-a", "/other/x": ""} {
		safely(t, "firstBelowRoot "+abs, func() {
			got, below := c.firstBelowRoot(abs)
			if got != want || below != (want != "") {
				t.Errorf("firstBelowRoot(%q) = %q, %v; want %q", abs, got, below, want)
			}
		})
	}
}

func TestParamWordsValues(t *testing.T) {
	for tok, want := range map[string][]string{
		"${:-/x}":    {"${:-/x}"},            // no name: nothing to read
		"${A:-/x}":   {"${A:-/x}", "/x"},     // the default is a second reading
		"${A:-/x}/y": {"${A:-/x}/y", "/x/y"}, // the rest of the word follows it
		"${A:-/x":    {"${A:-/x"},            // unclosed
		"${A}":       {"${A}"},
		"${A#x}":     {"${A#x}"},
		"plain":      {"plain"},
		"${A:?m}/y":  {"${A:?m}/y"},
	} {
		safely(t, tok, func() {
			got, deep := paramWords(tok)
			if deep || !reflect.DeepEqual(got, want) {
				t.Errorf("paramWords(%q) = %q, deep=%v; want %q", tok, got, deep, want)
			}
		})
	}
}

func TestParamNestingBoundIsExact(t *testing.T) {
	got, deep := paramWords(nestedDefault(maxParamDepth))
	if deep || len(got) != maxParamDepth+1 {
		t.Errorf("%d levels: %d readings, deep=%v; want %d, false", maxParamDepth, len(got), deep, maxParamDepth+1)
	}
	if _, deep := paramWords(nestedDefault(maxParamDepth + 1)); !deep {
		t.Errorf("%d levels: not deep; the bound must refuse", maxParamDepth+1)
	}
	// The verdict of a command: 32 levels read, 33 refused by name, in a word
	// and in a directory of find.
	for _, c := range []struct {
		k     int
		cmd   string
		rule  string
		found bool
	}{
		{maxParamDepth, "ls " + nestedDefault(maxParamDepth), "", false},
		{maxParamDepth + 1, "ls " + nestedDefault(maxParamDepth+1), "bound", true},
		{maxParamDepth, "find " + nestedDefault(maxParamDepth) + " -name 'go-*'", "", false},
		{maxParamDepth + 1, "find " + nestedDefault(maxParamDepth+1) + " -name 'go-*'", "bound", true},
	} {
		f := CheckIn(c.cmd, home, "")
		if f.Found() != c.found || f.Rule != c.rule {
			t.Errorf("%d levels: %.50s...: got %+v; want rule %q", c.k, c.cmd, f, c.rule)
		}
	}
}

// The directory's own nesting bound, reached through searched directly: a
// command line meets globbedWord's bound first.
func TestSearchedRefusesTooDeepDirectory(t *testing.T) {
	c := testChecker("")
	if f := c.searched("find", []string{nestedDefault(maxParamDepth + 1), "-name", "go-*"}); f.Rule != "bound" {
		t.Errorf("too deep a directory: %+v; want a bound refusal", f)
	}
	if f := c.searched("find", []string{nestedDefault(maxParamDepth), "-name", "go-*"}); f.Found() {
		t.Errorf("a directory at the limit: %+v; want it read, not refused", f)
	}
}

func TestExitsValues(t *testing.T) {
	for tok, want := range map[string]bool{
		"${A:?m}":   true,
		"${A?m}":    true,
		"${A:?m}/x": true,
		"${A:-m}":   false,
		"${A}":      false,
		"${A:?m":    false, // unclosed
		"a{b:?}c":   false, // not a parameter: it does not start with ${
		"$A":        false,
		"":          false,
	} {
		safely(t, tok, func() {
			if got := exits(tok); got != want {
				t.Errorf("exits(%q) = %v; want %v", tok, got, want)
			}
		})
	}
}

func TestVarRefValues(t *testing.T) {
	type ref struct {
		name, after string
		ok          bool
	}
	for tok, want := range map[string]ref{
		"$A/x":      {"A", "/x", true},
		"${A}/x":    {"A", "/x", true},
		"${A:-d}/x": {"A", "/x", true},
		"${A:?m}/x": {"A", "/x", true},
		"${A?m}":    {"A", "", true},
		"${A#x}/y":  {"", "", false}, // rewrites the value: unknown
		"${A%x}":    {"", "", false},
		"${A:2}":    {"", "", false},
		"${A:-d}x":  {"", "", false}, // a character other than a slash follows
		"${A":       {"", "", false}, // unclosed
		"${:-d}":    {"", "", false}, // no name
		"$Ax":       {"Ax", "", true},
		"$A.x":      {"", "", false},
	} {
		safely(t, tok, func() {
			name, after, ok := varRef(tok)
			if (ref{name, after, ok}) != want {
				t.Errorf("varRef(%q) = %q, %q, %v; want %+v", tok, name, after, ok, want)
			}
		})
	}
}

func TestResolveExitsOfUnsetName(t *testing.T) {
	c := testChecker("/elsewhere")
	if abs, ok := c.resolve("${NOPE:?m}/x"); ok {
		t.Errorf("resolve(${NOPE:?m}/x) = %q; a command that exits lists nothing", abs)
	}
	if abs, ok := c.resolve("${NOPE:-m}/x"); !ok || !strings.HasPrefix(abs, "/elsewhere/") {
		t.Errorf("resolve(${NOPE:-m}/x) = %q, %v; want a path under the cwd", abs, ok)
	}
}

// resolveAny prefers the reading related to the root, above it or below it,
// over the first reading it can place.
func TestResolveAnyPrefersTheRoot(t *testing.T) {
	c := testChecker("/elsewhere")
	for tok, want := range map[string]string{
		"${X:-" + root + "/go-a}":        root + "/go-a",             // below
		"${X:-/Users/someone/Documents}": "/Users/someone/Documents", // above
		"${X:-" + root + "}":             root,
		"${X:-/unrelated}":               "/elsewhere/${X:-/unrelated}", // nothing related: the first
	} {
		if got, ok := c.resolveAny(tok); !ok || got != want {
			t.Errorf("resolveAny(%q) = %q, %v; want %q", tok, got, ok, want)
		}
	}
	if got, ok := testChecker("").resolveAny("${X:-/unrelated}"); !ok || got != "/unrelated" {
		t.Errorf("resolveAny with no cwd = %q, %v; want /unrelated", got, ok)
	}
}

// The guards whose deletion used to crash the binary: the value is asserted,
// a panic is reported as a failure of it.
func TestMalformedInputsHaveValues(t *testing.T) {
	safely(t, "expandBraces(abc)", func() {
		if got, ok := expandBraces("abc"); !ok || !reflect.DeepEqual(got, []string{"abc"}) {
			t.Errorf("expandBraces(abc) = %q, %v", got, ok)
		}
	})
	safely(t, "arithEnd unclosed", func() {
		if end, closed := arithEnd("((x", 0); end != 3 || !closed {
			t.Errorf("arithEnd(((x) = %d, %v; want 3, true", end, closed)
		}
	})
	for _, cmd := range []string{"A=1", "A=1 B=2", "A=1; B=2"} {
		safely(t, cmd, func() {
			if f := CheckIn(cmd, home, ""); f.Found() {
				t.Errorf("%q refused: %+v", cmd, f)
			}
		})
	}
	safely(t, "assignment then glob", func() {
		if f := CheckIn("A=1 ls -d "+root+"/go-*", home, ""); !f.Found() {
			t.Error("an assignment before the command hid the glob")
		}
	})
}
