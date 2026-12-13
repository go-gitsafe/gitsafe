package cloneroot

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// The second round of review of #226, each row with the verdict it must have.
func TestReview226RoundTwoVerdicts(t *testing.T) {
	nine := strings.Repeat("{a,b}", 9)  // 512 words, 45 bytes: the result bound alone
	eight := strings.Repeat("{a,b}", 8) // 256 words: at the bound
	five := "/{a,b,c,d}/{e,f,g,h}/{i,j,k,l}/{m,n,o,p}/{q,r,s,t}"
	for _, c := range []struct {
		name, cmd, cwd string
		refused        bool
	}{
		// the result bound maxWords, alone
		{"512 words from nine pairs", "ls " + nine, "", true},
		{"256 words from eight pairs", "ls " + eight, "", false},
		// find -maxdepth with an exact name: a depth that does not stop at the
		// root still walks every clone
		{"exact name, maxdepth 99", "find " + root + " -maxdepth 99 -name go-zpkg-recipes", "", true},
		{"exact name, maxdepth 2 from the root", "find " + root + " -maxdepth 2 -name go-zpkg-recipes", "", true},
		{"exact name, maxdepth 1 from the root", "find " + root + " -maxdepth 1 -name go-zpkg-recipes", "", false},
		{"exact name, maxdepth 99 inside one clone", "find " + root + "/go-x-y -maxdepth 99 -name go-zpkg-recipes", "", false},
		// over-refusals of the brace bound
		{"mkdir of 1024 directories elsewhere", "mkdir -p /var/tmp/x" + five, "", false},
		{"the same under a clone", "mkdir -p " + root + "/go-x-y" + five, "", false},
		{"the same relative, cwd in a clone", "mkdir -p x" + five, root + "/go-x-y", false},
		{"the same directly under the root", "mkdir -p " + root + five, "", true},
		{"the same under a glob segment", "mkdir -p " + root + "/go-*" + five, "", true},
		{"the same starting with a brace", "mkdir -p {a,b,c,d}" + five, root, true},
		{"the same with a dot-dot climbing out", "mkdir -p /var/tmp/x" + five + "/../../../../../Users", "", true},
		{"the same with a variable after the prefix", "mkdir -p /var/tmp/x" + five + "$X", "", true},
		{"ghissue prose that says bash", "ghissue -F - <<'EOF'\nthe bash shell lists " + root + "/go-zpkg-*\nEOF", "", false},
		{"a heredoc piped to a shell is still read", "bash <<'EOF'\nls -d " + root + "/go-zpkg-*\nEOF", "", true},
		{"double bracket pattern at the root", "[[ $out == *PASS* ]]", root, false},
		{"arithmetic command at the root", "(( n = 2 * 3 ))", root, false},
		{"a URL query at the root", "curl -s example.com?x=1", root, false},
		{"a ? glob at the root", "ls go-zpkg-?", root, true},
		{"a glob after an arithmetic command", "(( n = 2 * 3 )); ls go-*", root, true},
		// the README: globs in the path to the root count, a glob that ends AT it does not
		{"root path written with globs", "ls -d ~/*/VCS/GIT/*/go-*", "", true},
		{"a glob that stops at the root", "ls -d ~/*/VCS/GIT/local*", "", false},
		// sequence expressions
		{"sequence that builds the root's name", "ls -d ~/Documents/VCS/GIT/localhos{t..t}/go-*", "", true},
		{"sequence of letters", "ls -d ~/Documents/VCS/GIT/{k..m}ocalhost/go-*", "", true},
		{"sequence with an increment", "ls -d ~/Documents/VCS/GIT/{a..z..11}/go-zpkg-a", "", false},
		{"sequence over the bound", "ls {1..300}", "", true},
		{"sequence at the bound", "ls {1..256}", "", false},
	} {
		f := CheckIn(c.cmd, home, c.cwd)
		if f.Found() != c.refused {
			t.Errorf("%s: refused=%v (%+v), want %v\n  %q", c.name, f.Found(), f, c.refused, trunc(c.cmd))
		}
	}
}

// A name of a megabyte is read in one pass. A mutant that re-scans the prefix
// per character does not answer: the deadline turns that into a red test, not
// a hang (an answer within the deadline is the only thing asserted, no
// duration is compared).
func TestLongNameIsLinear(t *testing.T) {
	name := strings.Repeat("A", 1<<20)
	for _, cmd := range []string{
		": $" + name + " ; ls -d " + root + "/go-*",
		": ${" + name + "} ; ls -d " + root + "/go-*",
	} {
		done := make(chan Finding, 1)
		go func() { done <- CheckIn(cmd, home, "") }()
		select {
		case f := <-done:
			if !f.Found() || f.Rule != "glob" {
				t.Errorf("not refused: %+v", f)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("no answer for a 1 MiB variable name")
		}
	}
	if n := nameLen("ab9_-x"); n != 4 {
		t.Errorf("nameLen = %d, want 4", n)
	}
	if n := nameLen("9a"); n != 0 {
		t.Errorf("nameLen of a leading digit = %d, want 0", n)
	}
}

// The bound is on the COMMAND, not on a word: a megabyte of words of 256
// alternatives each is refused after a bounded amount of work. The effect
// asserted is the allocation count and the refusal.
func TestManyBraceWordsAreBoundedInAllocations(t *testing.T) {
	w := strings.Repeat("{a,b}", 8) + " "
	cmd := ": " + strings.Repeat(w, 400_000/len(w))
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f := CheckIn(cmd, home, "")
	runtime.ReadMemStats(&b)
	if !f.Found() || f.Rule != "glob" {
		t.Fatalf("not refused: %+v", f)
	}
	if n := b.Mallocs - a.Mallocs; n > 400_000 {
		t.Errorf("%d mallocs for a %d-byte command", n, len(cmd))
	}
}

// A NUL byte is what the tokenizer's own markers start with.
func TestNULIsRefusedByName(t *testing.T) {
	for _, cmd := range []string{"echo hi\x00", "\x00(", "ls\n\x00)\nls"} {
		if f := CheckIn(cmd, home, ""); f.Rule != "nul" {
			t.Errorf("%q: %+v, want rule nul", cmd, f)
		}
	}
}

// Every refusal quotes at most 80 bytes of the word, in each arm.
func TestRefusalQuotesAreClipped(t *testing.T) {
	long := strings.Repeat("z", 5000)
	for name, cmd := range map[string]string{
		"glob":     "ls -d " + root + "/go-" + long + "*",
		"overflow": "ls " + strings.Repeat("{a,b}", 9) + long,
		"search":   "find " + root + "/" + strings.Repeat("../", 1) + " -name '" + long + "*'",
	} {
		f := CheckIn(cmd, home, "")
		if !f.Found() {
			t.Errorf("%s: not refused", name)
			continue
		}
		if len(f.Match) > 80+len("…") {
			t.Errorf("%s: match is %d bytes", name, len(f.Match))
		}
	}
}

func TestSequence(t *testing.T) {
	for _, c := range []struct {
		body string
		want string
		seq  bool
	}{
		{"1..3", "1 2 3", true},
		{"3..1", "3 2 1", true},
		{"1..7..3", "1 4 7", true},
		{"1..7..-3", "1 4 7", true}, // a negative increment counts as its magnitude
		{"1..3..0", "1 2 3", true},  // a zero increment counts as 1
		{"a..c", "a b c", true},
		{"c..a", "c b a", true},
		{"a..3", "", false},
		{"x", "", false},
		{"1..2..x", "", false},
		{"1..2..3..4", "", false},
	} {
		els, ok := sequence(c.body)
		if ok != c.seq || strings.Join(els, " ") != c.want {
			t.Errorf("sequence(%q) = %q, %v; want %q, %v", c.body, els, ok, c.want, c.seq)
		}
	}
}

// newTestChecker builds the checker CheckIn builds, to reach its helpers.
func newTestChecker(cwd string) *checker {
	c := &checker{home: home, root: root, vars: map[string]string{}, bud: &cmdBudget{}, cwd: cwd}
	c.rsegs = strings.Split(strings.TrimPrefix(root, "/"), "/")
	return c
}

func TestQueryString(t *testing.T) {
	c := newTestChecker("")
	for _, w := range []struct {
		v    string
		want bool
	}{
		{"", false},
		{"a?x=1", true},
		{"a?=1", true},
		{"a?x", false},
		{"a=?", false},
		{"/a?x=1", false},
		{"~a?x=1", false},
		{"$a?x=1", false},
		{"a*?x=1", false},
		{"a[?x=1", false},
	} {
		if got := c.queryString(word{v: w.v}); got != w.want {
			t.Errorf("queryString(%q) = %v, want %v", w.v, got, w.want)
		}
	}
}

func TestElsewhere(t *testing.T) {
	for _, c := range []struct {
		tok, cwd string
		want     bool
	}{
		{"{a,b}", "/var/tmp", false},       // a brace first: the word starts anywhere
		{"x{a,b}", "/var/tmp", true},       // relative, cwd away from the root
		{"x{a,b}", root, false},            // relative, cwd AT the root
		{"x{a,b}", "", true},               // unplaceable, as the ordinary check skips it
		{"$X{a,b}", "/var/tmp", false},     // a variable first
		{"~{a,b}", "/var/tmp", false},      // a tilde first
		{"$X/a{b,c}", "/var/tmp", true},    // the directory is an unknown variable: unplaceable
		{"/x{a,b}", "", false},             // directly under /: above the root
		{"/var/x{a,b}", "", true},          // away from the root
		{root + "/x{a,b}", "", false},      // directly under the root
		{root + "/go-a/x{a,b}", "", true},  // inside one clone
		{root + "/go-*/x{a,b}", "", false}, // under a glob segment
		{"/var/x{a,b}/..", "", false},      // climbs out
		{"/var/x{a,b}$Y", "", false},       // a later variable
		{"/var/x{a,b}`y`", "", false},      // a later command substitution
		{"/var/x{a,b}~", "", false},        // a later tilde
	} {
		if got := newTestChecker(c.cwd).elsewhere(c.tok); got != c.want {
			t.Errorf("elsewhere(%q) in %q = %v, want %v", c.tok, c.cwd, got, c.want)
		}
	}
}

func TestIsName(t *testing.T) {
	for _, c := range []struct {
		s    string
		want bool
	}{
		{"", false}, {"a", true}, {"z", true}, {"A", true}, {"Z", true}, {"_", true},
		{"a0", true}, {"a9", true}, {"0a", false}, {"9", false},
		{"a-", false}, {"a@", false}, {"a[", false}, {"a`", false}, {"a{", false},
		{"a/", false}, {"a:", false},
	} {
		if got := isName(c.s); got != c.want {
			t.Errorf("isName(%q) = %v, want %v", c.s, got, c.want)
		}
	}
}

func TestVarRefUnclosed(t *testing.T) {
	if n, a, ok := varRef("${AB"); ok {
		t.Errorf("varRef(unclosed) = %q, %q, true", n, a)
	}
	if n, a, ok := varRef("${AB}/x"); !ok || n != "AB" || a != "/x" {
		t.Errorf("varRef(closed) = %q, %q, %v", n, a, ok)
	}
}

// A sequence longer than the bound is refused before it is built.
func TestSequenceBound(t *testing.T) {
	for _, c := range []struct {
		body string
		nil_ bool
	}{
		{"1..256", false}, {"1..257", true},
		{"1..511..2", false}, {"1..513..2", true}, {"256..1", false}, {"257..1", true},
	} {
		els, ok := sequence(c.body)
		if !ok || (els == nil) != c.nil_ {
			t.Errorf("sequence(%q) = %d els, %v; want nil=%v", c.body, len(els), ok, c.nil_)
		}
	}
}

// A sequence followed by a word that overflows is refused, not read as empty.
func TestSequenceThenOverflow(t *testing.T) {
	f := CheckIn("ls {1..2}"+strings.Repeat("{a,b}", 9), home, "")
	if f.Rule != "glob" {
		t.Errorf("want a glob refusal, got %+v", f)
	}
}
