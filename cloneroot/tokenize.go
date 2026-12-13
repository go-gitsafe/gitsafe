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
			if w.how[i] == escaped || (i > 0 && w.v[i-1] == '\\') || (w.how[i] == quoted && !absolute) {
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

// maxWords bounds a brace expansion.
const maxWords = 256

// expandBraces is the brace expansion of s (`a{b,c}d` is abd and acd); a
// brace with no comma is left as it is.
func expandBraces(s string) []string {
	open := strings.IndexByte(s, '{')
	if open < 0 {
		return []string{s}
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
		rest := expandBraces(s[open+1:])
		out := make([]string, 0, len(rest))
		for _, r := range rest {
			out = append(out, s[:open+1]+r)
		}
		return out
	}
	var out []string
	start := open + 1
	for _, end := range append(commas, close) {
		for _, tail := range expandBraces(s[start:end] + s[close+1:]) {
			out = append(out, s[:open]+tail)
			if len(out) >= maxWords {
				return out
			}
		}
		start = end + 1
	}
	return out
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

	flushWord := func() {
		if inWord {
			cur = append(cur, word{string(b), how})
			b, how, inWord = nil, nil, false
		}
	}
	flushSeg := func() {
		flushWord()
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
			}
		case c == ')':
			flushSeg()
			if n := len(frames); n > 0 {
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
