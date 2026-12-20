package msgfile

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// manyWordShapes hold $PWD copies of a directory of 2047 words: a command of a
// few KB whose cost is in the words its texts split into, read twice beside a
// brace list and copied three times when xargs could read them.
func manyWordShapes() map[string]string {
	cd := `cd "/a` + strings.Repeat(" x", 2047) + `"; `
	args := func(n int) string { return strings.Repeat(` "$PWD"`, n) }
	text := func(n int) string { return ` <<< "` + strings.TrimSpace(strings.Repeat("$PWD ", n)) + `"` }
	return map[string]string{
		"235 arguments":                    cd + "foo -F" + args(235),
		"235 arguments and a brace list":   cd + "foo -F" + args(235) + " {a,b}",
		"235 arguments, three brace lists": cd + "foo -F" + args(235) + " {a,b} {c,d} {e,f}",
		"110 arguments and a brace list":   cd + "foo -F" + args(110) + " {a,b}",
		"a here-string of 400":             cd + "{ foo; }" + text(400),
		"a here-string of 800":             cd + "{ foo; }" + text(800),
		"xargs in braces fed 800":          cd + "{ xargs foo; }" + text(800),
		"xargs fed 100":                    cd + "xargs foo" + text(100),
		"xargs fed 800":                    cd + "xargs foo" + text(800),
		"xargs fed 100 and a brace list":   cd + "xargs foo {a,b}" + text(100),
		"many here-strings":                cd + strings.Repeat("{ ", 8) + "foo; " + strings.Repeat("}"+text(40)+"; ", 8),
	}
}

func TestRound25ManyWordsStayUnderTheCeiling(t *testing.T) {
	for name, cmd := range manyWordShapes() {
		before := allocated()
		Check(cmd, "/tmp", "/h")
		used, ceil := allocated()-before, memCeiling(len(cmd))
		t.Logf("%s: %d bytes in, %d allocated, ceiling %d", name, len(cmd), used, ceil)
		if used > ceil {
			t.Errorf("%s: %d bytes in, %d allocated, over the ceiling %d", name, len(cmd), used, ceil)
		}
	}
}

func TestRound25FedWordsAreChargedBeforeTheyAreSplit(t *testing.T) {
	for _, text := range []string{"xargs foo <<< 'a b'", "xargs foo <<E\na b\nE"} {
		f, err := syntax.NewParser().Parse(strings.NewReader(text), "")
		if err != nil {
			t.Fatal(err)
		}
		redirs := f.Stmts[0].Redirs
		w := &walker{b: &budget{}}
		if got := w.fed(redirs); len(got) != 2 || w.found.Found() {
			t.Fatalf("%q: fed gives %q, found %v: want two words", text, got, w.found.Found())
		}
		// one byte less than it needs: the text is built, its words are not.
		w = &walker{b: &budget{mem: MaxMemory - w.b.mem + 1}}
		if got := w.fed(redirs); got != nil || !w.found.Found() {
			t.Errorf("%q: over the budget, fed gives %q, found %v: want none and a refusal", text, got, w.found.Found())
		}
	}
	if got := blanks("a b\tc\u00a0d"); got != 3 {
		t.Errorf("blanks counts %d, want 3", got)
	}
}

// The README states which commands pass and which are refused; a change here must
// change it too.
func TestRound25StatedLimits(t *testing.T) {
	file := "-F " + r22Shared
	for _, cmd := range []string{
		// an expansion behind a wrapper that is not unwrapped, with no file option.
		"F='" + file + "'; flock /tmp/l git commit $F", "watch git tag $V", "tmux new git commit $F",
		// a glob with no file option.
		"git commit -m x *.go", "git tag *", "timeout 60 git commit -m x *.go",
		// words given to xargs by a way that is not read.
		"bash -c 'xargs git commit' <<< '" + file + "'", "eval 'xargs git commit' <<< '" + file + "'",
		`xargs git commit <<< "$X"`, "parallel git commit <<< '" + file + "'",
		// a search of the fleet's commands runs none of its words.
		"fleetverbs --match 'git commit -F' --cli x",
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q is refused now (%s): correct the README, which says it passes", cmd, f.Why)
		}
	}
	for _, cmd := range []string{
		"git tag $V", "f() { git tag $V; }", "sh -c 'git tag $V'", "nice git tag $V", "sudo git tag $V",
		"git commit -m x {a,b}.go", "timeout 60 git commit -m x {a,b}.go",
		"git commit -F *.txt",
		"timeout 60 git commit -m '2 readers: -F'", "timeout 60 git commit -m 'État : -F'",
		"{ cat; xargs git log; } <<< 'git commit " + file + "'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted now: correct the README, which says it is refused", cmd)
		}
	}
}
