package cloneroot

import "strings"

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
// is not a path at all. Prose (a word with a space in it: a commit message, a
// --gate text, a pattern handed to grep) is never a path. A QUOTED
// metacharacter counts only in a word that reads as an absolute path
// (`ls -d "<root>/go-*"`); an ESCAPED one never does (`<root>/go-\*`).
func (w word) pathLike() (string, bool) {
	if strings.ContainsAny(w.v, " \t\n") {
		return "", false
	}
	absolute := w.v != "" && strings.ContainsAny(w.v[:1], "/~$")
	b := []byte(w.v)
	for i := range b {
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
	var b braceBudget
	return b.expand(s)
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

// subshellOpen and subshellClose are one-word segments tokenize emits for a
// `(` and a `)` outside any quote: a `cd` between them does not outlive them.
// A NUL cannot be typed in a command, so no real word is one of them.
const (
	subshellOpen  = "\x00("
	subshellClose = "\x00)"
)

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

	flushWord := func() {
		if inWord {
			if skipTarget {
				skipTarget = false
			} else {
				cur = append(cur, word{string(b), how})
			}
			b, how, inWord = nil, nil, false
		}
	}
	flushSeg := func() {
		flushWord()
		skipTarget = false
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
		case c == '$' && strings.HasPrefix(cmd[i:], "$(("):
			// Arithmetic: `*` there multiplies. One opaque word, to the matching
			// `))` (or the end of the text).
			depth := 0
			j := i + 1
			for ; j < len(cmd); j++ {
				if cmd[j] == '(' {
					depth++
				} else if cmd[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			add('_', quoted)
			i = j
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
			// ANSI-C quoting: a backslash escapes the closing quote inside it.
			i += 2
			inWord = true
			for i < len(cmd) && cmd[i] != '\'' {
				if cmd[i] == '\\' && i+1 < len(cmd) {
					i++
				}
				add(cmd[i], quoted)
				i++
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
			for i+1 < len(cmd) && strings.IndexByte("<>&|", cmd[i+1]) >= 0 {
				i++
			}
			skipTarget = true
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
				}
			}
		case c == '`':
			flushSeg()
			if n := len(frames); n > 0 && frames[n-1].backtick {
				frames = frames[:n-1]
				inDouble = true
			}
		case c == ';' || c == '&' || c == '|' || c == '\n':
			flushSeg()
		default:
			add(c, bare)
		}
	}
	flushSeg()
	return segs
}
