package msgfile

import (
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// quote1 single-quotes s for a shell.
func quote1(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// nestedEval is `eval 'eval ... payload'` depth levels deep.
func nestedEval(depth int, payload string) string {
	s := payload
	for i := 0; i < depth; i++ {
		s = "eval " + quote1(s)
	}
	return s
}

// nestedExpansion is ${a:-${a:-...x...}} about n bytes long, one default per line.
func nestedExpansion(n int) string {
	k := n / 7
	return strings.Repeat("${a:-\n", k) + "x" + strings.Repeat("}", k)
}

// adversarial are the shapes of rounds 9 and 10 that multiplied work by depth.
func adversarial() map[string]string {
	plain := strings.Repeat("a ", 5000)
	longDir := "cd /" + strings.Repeat("d", MaxPath-8) + "; "
	return mergeShapes(recursionShapes(), map[string]string{
		"7 nested eval, 10 KB payload":    nestedEval(7, plain),
		"8 nested eval, 10 KB payload":    nestedEval(8, plain),
		"sh -c around 6 eval, 10 KB":      "sh -c " + quote1(nestedEval(6, plain)),
		"nested expansion 8 KB":           nestedExpansion(8 << 10),
		"nested expansion 32 KiB":         nestedExpansion(32 << 10),
		"nested expansion in eval 16 KiB": "eval " + quote1(nestedExpansion(16<<10)),
		"nested substitution":             strings.Repeat("$(", 7) + plain + strings.Repeat(")", 7),
		// round 11: the memo key once copied the directory on every call, a hit included
		"long directory, short evals":        longDir + strings.Repeat("eval 'a'; ", 15000),
		"long directory, short evals, nl":    longDir + strings.Repeat("eval 'a'\n", 17000),
		"long directory, here-string shells": longDir + strings.Repeat("sh <<< a; ", 15000),
		// round 12: a command NAME that expands to the long directory was folded, uncharged
		"long directory as the command name":   longDir + strings.Repeat("$PWD;\n", 2000),
		"long non-ASCII directory as the name": "cd /" + strings.Repeat("ȿ", 1900) + "; " + strings.Repeat("$PWD;\n", 3000),
		"long directory, repeated eval text":   longDir + "eval " + quote1(strings.Repeat("eval 'a'; ", 300)),
	})
}

// mergeShapes is the union of two named sets of texts (round 13: the recursion
// shapes of every reviewer seed the fuzz target and the allocation ceiling too).
func mergeShapes(a, b map[string]string) map[string]string {
	for k, v := range b {
		a[k] = v
	}
	return a
}

// TotalAlloc is bounded by a constant multiple of the input for every shape that
// multiplied work by its depth, and the multiple is the measured one.
func TestAdversarialShapesStayUnderTheCeiling(t *testing.T) {
	for name, cmd := range adversarial() {
		before := allocated()
		f := Check(cmd, "/tmp", "/h")
		used := allocated() - before
		if used > memCeiling(len(cmd)) {
			t.Errorf("%s: a %d-byte command allocated %d bytes (found=%v), over %d", name, len(cmd), used, f.Found(), memCeiling(len(cmd)))
		}
	}
}

// A nested text read clean once is not read again by the other dialect: reading
// 7 nested evals costs about two parses per level, not 2^7.
func TestNestedEvalIsReadOncePerLevel(t *testing.T) {
	parses := 0
	onStmt = func() { parses++ }
	defer func() { onStmt = func() {} }()
	if f := Check(nestedEval(7, "a b"), "/tmp", "/h"); f.Found() {
		t.Fatalf("a plain nested eval is refused: %v", f)
	}
	if limit := 2 * (7 + 1) * 2; parses > limit {
		t.Errorf("%d statements walked, want at most %d (one reading per level and dialect)", parses, limit)
	}
}

// Only a `$` the parser reads as an expansion is charged: ordinary long commands
// pass.
func TestOrdinaryLongCommandsPass(t *testing.T) {
	code := strings.Repeat("fmt.Println(\"it's $x\")\n", 300)
	for name, cmd := range map[string]string{
		"echo of single-quoted dollars": "echo " + strings.Repeat("'$' ", 1400),
		"quoted heredoc script":         "cat > x.sh <<'EOF'\n" + strings.Repeat("echo \"$HOME\" $1;\n", 400) + "EOF",
		"quoted heredoc Go":             "cat > x.go <<'EOF'\n" + strings.Repeat("fmt.Println(\"x\")\n", 400) + "EOF",
		"git commit -m 98 KB":           "git commit -m " + quote1(strings.Repeat("word ", 19600)),
		"go heredoc with dollars":       "cat > x.go <<'EOF'\n" + code + "EOF",
	} {
		if f := Check(cmd, "/tmp", "/h"); f.Found() {
			t.Errorf("%s (%d bytes): refused: %v", name, len(cmd), f)
		}
	}
}

// the advisory tool's file is a message file as ghissue's is.
func TestGhadvisoryBodyFileIsRead(t *testing.T) {
	const m = "/x/claude-1/scratchpad/m.md"
	for _, cmd := range []string{
		"ghadvisory o/r --new --body-file " + m,
		"ghadvisory o/r edit 1 --body-file=" + m,
	} {
		if f := Check(cmd, "/x", "/h"); !f.Hit() {
			t.Errorf("%q: want a refusal of the scratchpad file, got %+v", cmd, f)
		}
	}
}

// rbash and pdksh are shells of five letters: fed on stdin they are read.
func TestFiveLetterShellsAreRead(t *testing.T) {
	const m = "/x/claude-1/scratchpad/m.txt"
	for _, sh := range []string{"rbash", "pdksh"} {
		cmd := sh + " <<'EOF'\ngit commit -F " + m + "\nEOF"
		if f := Check(cmd, "/x", "/h"); !f.Found() { // round 19: refused as not top-level
			t.Errorf("%q: want a refusal, got %+v", cmd, f)
		}
	}
}

// plainParam reads the node: only the four plain spellings are known.
func TestPlainParamKnowsOnlyHomeAndPwd(t *testing.T) {
	for cmd, want := range map[string]string{
		"echo $HOME":      "$HOME",
		"echo ${HOME}":    "${HOME}",
		"echo $PWD":       "$PWD",
		"echo ${PWD}":     "${PWD}",
		"echo ${HOME:-x}": "",
		"echo ${#HOME}":   "",
		"echo ${!HOME}":   "",
		"echo $OTHER":     "",
	} {
		f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			t.Fatal(err)
		}
		var px *syntax.ParamExp
		syntax.Walk(f, func(n syntax.Node) bool {
			if p, ok := n.(*syntax.ParamExp); ok && px == nil {
				px = p
			}
			return px == nil
		})
		if got := plainParam(px); got != want {
			t.Errorf("%q: plainParam = %q, want %q", cmd, got, want)
		}
	}
}
