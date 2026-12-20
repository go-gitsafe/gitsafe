package msgfile

import (
	"strings"
	"testing"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// emptyHeredoc reports whether s has a heredoc with no body: unterminated, so the
// text a wrapper appends would become its body.
func emptyHeredoc(s string) bool {
	f, err := syntax.NewParser().Parse(strings.NewReader(s), "")
	if err != nil {
		return false
	}
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if r, ok := n.(*syntax.Redirect); ok && (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && (r.Hdoc == nil || len(r.Hdoc.Parts) == 0) {
			found = true
		}
		return true
	})
	return found
}

// FuzzCheck holds three properties over any text: Check returns in bounded time
// without panicking; a command refused for the file it names is still refused
// inside a subshell, a brace group, a command substitution and an `if` (the four
// wrappers below; a text scanner lost track of them, the parser must not); and
// every text of mustRefuse, seeded here, is refused (the absolute oracle: the
// property above returns when a text is allowed, so it alone cannot hold an
// evasion that was put back).
func FuzzCheck(f *testing.F) {
	const m = "/x/claude-1/scratchpad/m.txt"
	for _, s := range []string{
		"git commit -F " + m,
		"git commit -m \"$(cat <<'EOF'\nit's done\nEOF\n)\" && ghpr o/r create --body-file " + m,
		"2>&1 git commit -F " + m,
		"git 2>/dev/null commit -F " + m,
		"bash <<'EOF'\ngit commit -F " + m + "\nEOF",
		"zsh <<<'git commit -F " + m + "'",
		"env -C /x/claude-1/scratchpad git commit -F m.txt",
		"echo $'it\\'s'; git commit -F " + m,
		"(( n = 1 << 2 )); git commit -F " + m,
		"echo <<",
		"# it's\ngit commit -F " + m,
		"cat <<EOF | git commit -F " + m + "\nbody\nEOF",
	} {
		f.Add(s)
	}
	// the absolute oracle: these seeds are refused, whatever the lane mutates.
	absolute := map[string]bool{}
	for _, s := range mustRefuse() {
		f.Add(s)
		absolute[s] = true
	}
	// the shapes that multiplied work by depth (rounds 9 and 10) are seeds.
	for _, s := range adversarial() {
		f.Add(s)
	}
	// so are those whose words are read twice or copied (round 25).
	for _, s := range manyWordShapes() {
		f.Add(s)
	}
	for _, s := range copiedWordShapes() { // round 26
		f.Add(s)
	}
	for _, s := range longWordShapes() { // round 27
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		// a trailing backslash joins the wrapper's newline into the command: the
		// wrapped text is a different command, not the same one.
		if len(s) > 64<<10 || strings.HasSuffix(s, `\`) {
			return
		}
		start := time.Now()
		mem0 := allocated()
		base := Check(s, "/x/claude-1/scratchpad", "/h")
		if used := allocated() - mem0; used > memCeiling(len(s)) {
			t.Fatalf("a %d-byte command allocated %d bytes, over %d: growth the budget does not charge", len(s), used, memCeiling(len(s)))
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("took %v", d)
		}
		if absolute[s] && !base.Found() {
			t.Fatalf("%q reads a file in the scratchpad root and is allowed", s)
		}
		// round 13: the gate is a property of the tree the parser builds. A text the
		// guard admits builds a tree no deeper than maxTreeDepth, whatever its shape.
		if !base.Found() && mayInvolve(s) {
			if d, _ := parseBoth(t, s); d > maxTreeDepth {
				t.Fatalf("a %d-byte text is admitted and builds a tree %d deep, over %d", len(s), d, maxTreeDepth)
			}
		}
		if !base.Found() || base.Path == "" {
			return // allowed, or refused for a bound or a parse: nothing to compare
		}
		if emptyHeredoc(s) {
			return // an unterminated heredoc takes the wrapper's closing line as its body
		}
		for _, w := range []string{"(" + s + "\n)", "{ " + s + "\n}", "echo $(" + s + "\n)", "if true; then " + s + "\nfi"} {
			if !Check(w, "/x/claude-1/scratchpad", "/h").Found() {
				t.Fatalf("%q is refused, but %q is not", s, w)
			}
		}
	})
}
