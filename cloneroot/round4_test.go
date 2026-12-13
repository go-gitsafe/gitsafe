package cloneroot

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Round 4 of the review of #226. Every row goes through CheckIn, the entry the
// hook calls.

// The braces of a `${NAME…}` are the parameter's, quoted or not: the review
// found `ls -d "${HOME}"/<root>/go-*` allowed at any cwd because pathLike
// folded the braces to `_` and the word read as the unknown `$_HOME_`.
func TestQuotedParameterBracesAreRead(t *testing.T) {
	glob := "/Documents/VCS/GIT/localhost/go-*"
	for _, c := range []struct {
		name, cmd, cwd string
		refused        bool
	}{
		{"unquoted", "ls -d ${HOME}" + glob, "", true},
		{"quoted", `ls -d "${HOME}"` + glob, "", true},
		{"quoted, cwd the root", `ls -d "${HOME}"` + glob, root, true},
		{"quoted, bare dollar form", `ls -d "$HOME"` + glob, "", true},
		{"root inside the quotes", `ls -d "${HOME}/Documents/VCS/GIT/localhost"/go-*`, "", true},
		{"quoted with :?", `ls -d "${HOME:?}"` + glob, "", true},
		{"quoted with a comma in the default", `ls -d "${HOME:-x,y}"` + glob, "", true},
		{"assigned variable, quoted", "R=" + root + `; ls -d "${R}"/go-*`, "", true},
		{"assigned variable, nested default", "R=" + root + `; ls -d "${R:-${HOME}}"/go-*`, "", true},
		{"another variable", `ls -d "${OTHER}"` + glob, "", false},
		{"a name that only starts like HOME", `ls -d "${HOMEx}"` + glob, "", false},
		{"text after the brace", `ls -d "${HOME}x"/go-*`, "", false},
		{"an escaped dollar is no parameter", `ls -d "\${HOME}"` + glob, "", false},
		{"a quoted brace expansion stays data", `ls -d "` + root + `/go-x-y"/{a,b}`, "", false},
		{"a bare brace expansion still expands", "ls -d " + root + "/{go-*,x}", "", true},
	} {
		if f := CheckIn(c.cmd, home, c.cwd); f.Found() != c.refused {
			t.Errorf("%s: %+v, refused want %v\n  %q", c.name, f, c.refused, trunc(c.cmd))
		}
	}
	// the rule name of the reviewer's reproductions
	if f := CheckIn(`ls -d "${HOME}"`+glob, home, ""); f.Rule != "glob" {
		t.Errorf("rule = %q, want glob", f.Rule)
	}
}

// `((cd /var); ls go-*)` is two nested subshells, not arithmetic: bash 3.2.57
// runs the ls. An unterminated `((` is a syntax error (rc 2) in bash.
func TestDoubleParenWithoutAdjacentCloseIsNotArithmetic(t *testing.T) {
	for _, c := range []struct {
		name, cmd string
		refused   bool
	}{
		{"nested subshells", "((cd /var); ls go-*)", true},
		{"arithmetic, then a glob", "(( n = 2 * 3 )); ls go-*", true},
		{"arithmetic, with parentheses inside", "(( n = (2 * 3) )) ", false},
		{"arithmetic with a star", "(( n = 2 * 3 ))", false},
		{"unterminated, a syntax error in bash", "((x=1 ; ls go-*", false},
		{"empty arithmetic", "(())", false},
	} {
		if f := CheckIn(c.cmd, home, root); f.Found() != c.refused {
			t.Errorf("%s: %+v, refused want %v\n  %q", c.name, f, c.refused, c.cmd)
		}
	}
	for _, c := range []struct {
		s     string
		arith bool
	}{{"((a))", true}, {"((a)", true}, {"((a); b)", false}, {"(())", true}, {"((a)(b))", true}} {
		if got := isArith(c.s, 0); got != c.arith {
			t.Errorf("isArith(%q) = %v, want %v", c.s, got, c.arith)
		}
	}
}

// The bounds of the brace expansion, driven through CheckIn. Each is asserted
// as a REFUSAL at a boundary, which does not move with the build.
func TestExpansionBoundsAtTheEntryPoint(t *testing.T) {
	alts := func(n int) string { // {a0,a1,…}: n alternatives, no sequence
		s := make([]string, n)
		for i := range s {
			s[i] = "a" + strconv.Itoa(i)
		}
		return "{" + strings.Join(s, ",") + "}"
	}
	for _, c := range []struct {
		name, cmd string
		refused   bool
	}{
		{"maxWords, sequence, 256", "ls {1..256}", false},
		{"maxWords, sequence, 257", "ls {1..257}", true},
		{"maxWords, commas, 256", "ls " + alts(256), false},
		{"maxWords, commas, 257", "ls " + alts(257), true},
		// the work bound: n nested non-expansion braces cost n(n+1)/2 bytes
		{"maxBraceWork, 361 open braces", "ls " + strings.Repeat("{", 361), false},
		{"maxBraceWork, 362 open braces", "ls " + strings.Repeat("{", 362), true},
		// maxCmdLeaves: the alternatives of every brace word of the command, summed
		// The budget is read before each word starts, so the word that crosses
		// it is expanded and the NEXT one is refused: 4096 leaves allowed, 4097
		// refused at the following word.
		{"maxCmdLeaves, 4096 spent, the next word still expands", ": " + strings.Repeat("{a,b} ", 2048) + "{a,b}", false},
		{"maxCmdLeaves, 4096 then one word", ": " + strings.Repeat("{a,b} ", 2048), false},
		{"maxCmdLeaves, 4097 then one word", ": " + strings.Repeat("{a,b} ", 2047) + "{a,b,c} {a,b}", true},
		{"maxCmdLeaves, 4097, no word after", ": " + strings.Repeat("{a,b} ", 2047) + "{a,b,c}", false},
		// a word that cannot reach the root is let through even when too big
		{"over the bound but provably elsewhere", "ls /var/tmp/x" + alts(257), false},
		{"over the bound under the root", "ls " + root + "/" + alts(257), true},
	} {
		if f := CheckIn(c.cmd, home, ""); f.Found() != c.refused {
			t.Errorf("%s: %+v, refused want %v", c.name, f, c.refused)
		}
	}
}

// maxCmdWork: a command of words each under the word bound but together over
// the command's work budget is refused, fail closed, at the exact word whose
// predecessors spent the budget. The per-word work is MEASURED here with
// expandBracesWork, so the boundary is computed, not copied from a figure.
func TestCommandWorkBudgetFailsClosed(t *testing.T) {
	heavy := strings.Repeat("{", 300)
	_, w, ok := expandBracesWork(heavy)
	if !ok || w <= 0 || w >= maxBraceWork {
		t.Fatalf("heavy word: work %d ok %v", w, ok)
	}
	// word k starts only if the k-1 before it spent at most maxCmdWork
	allowed := maxCmdWork/w + 1
	cmd := func(k int) string { return ": " + strings.Repeat(heavy+" ", k) }
	if f := CheckIn(cmd(allowed), home, ""); f.Found() {
		t.Errorf("%d heavy words (work %d each): refused %+v", allowed, w, f)
	}
	f := CheckIn(cmd(allowed+1), home, "")
	if f.Rule != "glob" || !strings.Contains(f.Why, "too large to check") {
		t.Errorf("%d heavy words: %+v, want the too-large refusal", allowed+1, f)
	}
	// once spent, even a brace word that is harmless in itself is refused
	if f := CheckIn(cmd(allowed+1)+" /var/tmp/x{a,b}", home, ""); !f.Found() {
		t.Errorf("after the budget: allowed")
	}
}

// The command-wide bound keeps the cost of a command of many brace words far
// below what the same words cost with no command bound. Both are measured in
// this process, in the same binary: the ablated path expands every word of the
// command the way globbedWord does but with no cmdBudget, so the DISTANCE is
// asserted and no absolute figure that a -race or 32-bit build would move.
// Measured at this commit, 399,998-byte command (9756 words of 256
// alternatives), darwin/arm64: plain build guarded 133,396 mallocs against
// 26,224,475 unguarded (a factor of 197); -race guarded 148,546 against
// 34,926,709 (a factor of 235). The assertion is a factor of 10, a margin of
// about 20 on either build; the guard is a const, so it cannot be switched off
// in-process and the unguarded side is the same expansion run without it.
func TestManyBraceWordsAreBoundedInAllocations(t *testing.T) {
	w := strings.Repeat("{a,b}", 8) + " "
	cmd := ": " + strings.Repeat(w, 400_000/len(w))

	mallocs := func(f func()) uint64 {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		f()
		runtime.ReadMemStats(&b)
		return b.Mallocs - a.Mallocs
	}
	var f Finding
	guarded := mallocs(func() { f = CheckIn(cmd, home, "") })
	if !f.Found() || f.Rule != "glob" {
		t.Fatalf("not refused: %+v", f)
	}
	unguarded := mallocs(func() {
		for _, ws := range tokenize(cmd) {
			for _, w := range ws {
				if tok, _ := w.pathLike(); strings.Contains(tok, "{") {
					expandBracesWork(tok)
				}
			}
		}
	})
	t.Logf("%d-byte command: guarded %d mallocs, unguarded %d", len(cmd), guarded, unguarded)
	if guarded*10 > unguarded {
		t.Errorf("guarded %d mallocs against %d unguarded: the command bound is not holding", guarded, unguarded)
	}
}
