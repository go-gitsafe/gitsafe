package cloneroot

import (
	"strings"
	"sync/atomic"
)

// How a byte of a word was written.
const (
	bare    uint8 = iota // unquoted: the shell expands it
	quoted               // inside '…' or "…"
	escaped              // behind a backslash
)

// word is one shell word with its quotes removed. how[i] says how v[i] was
// written, so a quoted or escaped metacharacter is data, not a glob.
type word struct {
	v   string
	how []uint8
}

// pathLike returns the word as a path to test for a glob, with every
// metacharacter that is data replaced by an underscore; false for a word that
// is not a path at all. Prose (an ALTERNATIVE with a space in it: a commit
// message, a --gate text, a pattern handed to grep) is never a path, but that
// is judged by the caller AFTER the brace expansion, per alternative
// (proseAlt): a space in one alternative must not hide another. A QUOTED
// metacharacter counts only in a word that reads as an absolute path
// (`ls -d "<root>/go-*"`); an ESCAPED one never does (`<root>/go-\*`).
func (w word) pathLike() (string, bool) {
	absolute := w.v != "" && strings.ContainsAny(w.v[:1], "/~$")
	b := []byte(w.v)
	// The braces of a `${NAME…}` are the parameter's own, not a brace
	// expansion's: bash does not brace-expand inside one, quoted or not, and
	// folding them to `_` made `"${HOME}"` read as the unknown variable
	// `$_HOME_` (TestQuotedParameterBracesAreRead). param is the depth of the
	// `${` open at b[i]; a comma inside one is never a brace separator.
	param := 0
	for i := range b {
		switch b[i] {
		case '{':
			if param > 0 || (i > 0 && b[i-1] == '$' && w.how[i-1] != escaped) {
				param++
				continue
			}
		case '}':
			if param > 0 {
				param--
				continue
			}
		case ',':
			if param > 0 {
				b[i] = '_'
				continue
			}
		}
		switch b[i] {
		case '*', '?', '[':
			// A quoted `[` is a character class of a regex handed to grep, never
			// the spelling of a listing (TestReview226Verdicts).
			if w.how[i] == escaped || (i > 0 && w.v[i-1] == '\\') || (w.how[i] == quoted && (!absolute || b[i] == '[')) {
				b[i] = '_'
			}
		case '{', '}', ',':
			if w.how[i] != bare {
				b[i] = '_'
			}
		}
	}
	return string(b), true
}

// The two bounds of a brace expansion. maxWords bounds its RESULT (words
// produced) and maxBraceWork bounds its WORK (bytes of string examined or
// built, nested braces included): a result bound alone does not stop
// `{,}{,}…` from building a long string at every level before the first
// result exists (cmd/guard-bash TestBraceBombIsRefusedUnderMemoryLimit).
const (
	maxWords     = 256
	maxBraceWork = 1 << 16
)

// braceBudget is what is left of both bounds for ONE word.
type braceBudget struct{ words, work int }

// expandBraces is the brace expansion of s (`a{b,c}d` is abd and acd); a
// brace with no comma is left as it is. ok is false when either bound was
// reached: the words are then incomplete and the caller must not treat the
// word as checked.
func expandBraces(s string) (out []string, ok bool) {
	out, _, ok = expandBracesWork(s)
	return out, ok
}

// expandBracesWork is expandBraces that also reports the work it spent, for
// the command-wide bound (cmdBudget).
func expandBracesWork(s string) (out []string, work int, ok bool) {
	var b braceBudget
	out, ok = b.expand(s)
	return out, b.work, ok
}

func (b *braceBudget) expand(s string) ([]string, bool) {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		b.words++
		return []string{s}, b.words <= maxWords
	}
	b.work += len(s)
	if b.work > maxBraceWork {
		return nil, false
	}
	depth, close := 0, -1
	var commas []int
scan:
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				close = i
				break scan
			}
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		}
	}
	if close > 0 && len(commas) == 0 {
		if els, isSeq := sequence(s[open+1 : close]); isSeq {
			if els == nil { // longer than the bound
				return nil, false
			}
			var out []string
			for _, el := range els {
				tails, ok := b.expand(el + s[close+1:])
				if !ok {
					return nil, false
				}
				for _, tail := range tails {
					out = append(out, s[:open]+tail)
				}
			}
			return out, true
		}
	}
	if close < 0 || len(commas) == 0 {
		// Not a brace expansion: the rest may still hold one.
		rest, ok := b.expand(s[open+1:])
		if !ok {
			return nil, false
		}
		out := make([]string, 0, len(rest))
		for _, r := range rest {
			out = append(out, s[:open+1]+r)
		}
		return out, true
	}
	var out []string
	start := open + 1
	for _, end := range append(commas, close) {
		tails, ok := b.expand(s[start:end] + s[close+1:])
		if !ok {
			return nil, false
		}
		for _, tail := range tails {
			out = append(out, s[:open]+tail)
		}
		start = end + 1
	}
	return out, true
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

// subshellOpen and subshellClose are one-word segments tokenize emits for a
// `(` and a `)` outside any quote: a `cd` between them does not outlive them.
// A NUL cannot be typed in a command, so no real word is one of them.
const (
	subshellOpen  = "\x00("
	subshellClose = "\x00)"
	// cmdsubClose follows the end of a command substitution written inside
	// double quotes, and every backtick: the next word is an argument of the
	// command around it, not a command of its own (`ls $(pwd) <root>/go-*`).
	cmdsubClose = "\x00]"
	// hereStringMark starts the one-word segment of a `<<<` target.
	hereStringMark = "\x00<"
)

// arithEnd scans from the `((` at cmd[i] to the parenthesis that balances it
// and returns its index (len(cmd) when unterminated). A `((` is arithmetic only
// when that parenthesis is the second of an adjacent `))`: in
// `((cd /var); ls go-*)` it is not, bash reads two nested subshells and runs
// `ls` (measured, bash 3.2.57: it lists the clones and returns 0). An
// unterminated `((` is a syntax error in bash (rc 2), so it may swallow the line.
//
// Every parenthesis is matched ONCE, by a stack (parenMatch), and arithEnd
// reads the answer: a scan from each `((` to the end of the text is quadratic
// in the text (6.1 s of user CPU at 400 kB, TestArithScanPassesOverTextOnce
// holds the pass count that separates the two by construction), and the
// guard that burns that is the guard that is switched off.
func arithEnd(cmd string, i int) (end int, closed bool) {
	return arithEndAt(cmd, parenMatch(cmd), i)
}

// parenMatchCalls counts whole-text passes. It is the deterministic instrument
// of the linearity gate: the quadratic scan took one pass per `((`, tokenize
// takes exactly one per text (see the single call at the top of tokenize), so a
// count that GROWS with the text is the regression itself -- read without a
// clock, so no load can move it (TestArithScanPassesOverTextOnce). There is no
// clock left in that gate, and the reason is measured: at a 1-minute load
// average of 66 the HEALTHY `$((`-shape ratio was 9.58 while its own ABLATED
// ratio was 8.11, so for that shape the wall clock ranked the fix below the
// defect. One atomic add beside a pass over the whole text is not a cost worth
// a build tag.
var parenMatchCalls atomic.Int64

// parenMatch[i] is the index of the `)` that closes the `(` at cmd[i], or -1
// (not a `(`, or never closed). One pass, quotes ignored, a `)` with nothing
// open is skipped: the same pairing the scan from a `(` gives.
func parenMatch(cmd string) []int32 {
	parenMatchCalls.Add(1)
	match := make([]int32, len(cmd))
	var open []int32
	for j := 0; j < len(cmd); j++ {
		match[j] = -1
		switch cmd[j] {
		case '(':
			open = append(open, int32(j))
		case ')':
			if n := len(open); n > 0 {
				match[open[n-1]] = int32(j)
				open = open[:n-1]
			}
		}
	}
	return match
}

func arithEndAt(cmd string, match []int32, i int) (end int, closed bool) {
	j := int(match[i])
	if j < 0 {
		return len(cmd), true
	}
	return j, cmd[j-1] == ')' && j-1 > i+1
}

// isArith reports whether the `((` at cmd[i] opens an arithmetic command.
func isArith(cmd string, i int) bool { _, ok := arithEnd(cmd, i); return ok }

func isArithAt(cmd string, match []int32, i int) bool {
	_, ok := arithEndAt(cmd, match, i)
	return ok
}

// tokenize reads cmd the way the shell splits it: into simple commands, each a
// list of words with quote removal done and a backslash-newline joined away.
// A `;` `&` `|` newline, a parenthesis or a backtick ends a command; so does
// the `$(` of a command substitution, also inside double quotes. A comment is
// dropped. It never fails: an unterminated quote runs to the end.
func tokenize(cmd string) [][]word {
	var segs [][]word
	var cur []word
	var b []byte
	var how []uint8
	inWord := false
	skipTarget := false // the next word is a redirection's target
	hereStr := false    // ... of a `<<<`: a string a shell may read as a command line
	match := parenMatch(cmd)

	flushWord := func() {
		if inWord {
			if skipTarget {
				skipTarget = false
				if hereStr {
					segs = append(segs, []word{{v: hereStringMark + string(b)}})
					hereStr = false
				}
			} else {
				cur = append(cur, word{string(b), how})
			}
			b, how, inWord = nil, nil, false
		}
	}
	flushSeg := func() {
		flushWord()
		skipTarget, hereStr = false, false
		if len(cur) > 0 {
			segs = append(segs, cur)
			cur = nil
		}
	}
	add := func(c byte, h uint8) {
		b = append(b, c)
		how = append(how, h)
		inWord = true
	}

	// frames remember where a `$(` or a backtick opened inside double quotes,
	// so the closing one returns to them.
	type frame struct {
		parens   int
		backtick bool
	}
	var frames []frame
	inDouble := false

	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if inDouble {
			switch {
			case c == '\\' && i+1 < len(cmd):
				i++
				switch cmd[i] {
				case '\n':
				case '$', '"', '\\', '`':
					add(cmd[i], escaped)
				default:
					add('\\', quoted)
					add(cmd[i], quoted)
				}
			case c == '"':
				inDouble = false
			case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
				flushSeg()
				frames = append(frames, frame{})
				inDouble = false
				i++
			case c == '`':
				flushSeg()
				frames = append(frames, frame{backtick: true})
				inDouble = false
			default:
				add(c, quoted)
			}
			continue
		}
		switch {
		case c == '\\':
			if i+1 < len(cmd) {
				i++
				if cmd[i] != '\n' {
					add(cmd[i], escaped)
				}
			}
		case c == '$' && strings.HasPrefix(cmd[i:], "$((") && isArithAt(cmd, match, i+1):
			// Arithmetic: `*` there multiplies. One opaque word, to the matching
			// `))` (or the end of the text). `$((cd x); ls)` is not arithmetic: no
			// `))` closes it, so it is a command substitution of a subshell and
			// falls to the `$` and `(` arms (bash 3.2.57 and zsh 5.9 run the `ls`).
			j, _ := arithEndAt(cmd, match, i+1)
			add('_', quoted)
			i = j
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
			// ANSI-C quoting: a backslash escapes the closing quote inside it. A
			// backslash sequence (`\x6c`, `\154`, `l`) names a byte this
			// cannot decode, so the text holding one is UNKNOWN: one bare `*`
			// stands for it, and a segment that may be anything matches anything.
			i += 2
			inWord = true
			opaque := false
			start := len(b)
			for i < len(cmd) && cmd[i] != '\'' {
				if cmd[i] == '\\' && i+1 < len(cmd) {
					opaque = true
					i++
				}
				add(cmd[i], quoted)
				i++
			}
			if opaque {
				b, how = b[:start], how[:start]
				add('*', bare)
			}
		case c == '<' || c == '>':
			// A redirection is not part of the word before it, and its target is
			// not a word of the command. `<(` is a process substitution.
			if fd := string(b); inWord && fd != "" && strings.Trim(fd, "0123456789") == "" {
				b, how, inWord = nil, nil, false // `2>`: the descriptor is part of the operator
			}
			flushWord()
			if c == '<' && i+1 < len(cmd) && cmd[i+1] == '(' {
				break
			}
			here := strings.HasPrefix(cmd[i:], "<<<")
			for i+1 < len(cmd) && strings.IndexByte("<>&|", cmd[i+1]) >= 0 {
				i++
			}
			skipTarget, hereStr = true, here
		case c == '\'':
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				j = len(cmd) - i - 1
			}
			inWord = true
			for _, q := range []byte(cmd[i+1 : i+1+j]) {
				add(q, quoted)
			}
			i += j + 1
		case c == '"':
			inWord = true
			inDouble = true
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		case c == '#' && !inWord:
			for i < len(cmd) && cmd[i] != '\n' {
				i++
			}
			flushSeg()
		case c == '(' && i+1 < len(cmd) && cmd[i+1] == '(' && !inWord && len(cur) == 0 && len(frames) == 0 && isArithAt(cmd, match, i):
			// `((` opening a command is arithmetic, where `*` multiplies: nothing
			// of it is a word, to the matching `))` (TestReview226Verdicts).
			i, _ = arithEndAt(cmd, match, i)
		case c == '(':
			flushSeg()
			if n := len(frames); n > 0 {
				frames[n-1].parens++
			} else {
				segs = append(segs, []word{{v: subshellOpen}})
			}
		case c == ')':
			flushSeg()
			if n := len(frames); n == 0 {
				segs = append(segs, []word{{v: subshellClose}})
			} else {
				if frames[n-1].parens > 0 {
					frames[n-1].parens--
				} else if !frames[n-1].backtick {
					frames = frames[:n-1]
					inDouble = true
					segs = append(segs, []word{{v: cmdsubClose}})
				}
			}
		case c == '`':
			flushSeg()
			if n := len(frames); n > 0 && frames[n-1].backtick {
				frames = frames[:n-1]
				inDouble = true
			}
			segs = append(segs, []word{{v: cmdsubClose}})
		case c == ';' || c == '&' || c == '|' || c == '\n':
			flushSeg()
		default:
			add(c, bare)
		}
	}
	flushSeg()
	return segs
}
