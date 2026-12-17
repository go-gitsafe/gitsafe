// Package waiveenv refuses a command that assigns a fleet gate's waiver or skip
// variable, in whatever position the assignment sits.
//
// ⛔ Measured 2026-11-22 (go-fft docs round): four commands of the form
// `cd X && <WAIVER>=… gitpush …` ran with is_error:false. The operator's
// permissions.deny wildcard on the assignment did not fire, because Claude Code
// strips leading assignments from each sub-command BEFORE matching a pattern, so
// a pattern written over the assignment never sees it. Only a parse of the
// command can: this package does it, and guard-bash runs it with NO escape,
// since an escape for "set a waiver" would be the waiver.
//
// A name is a waiver when it is upper-case and ends in _SKIP, _WAIVE or _WAIVER
// (see [IsWaiverName]): a gate invented tomorrow is covered the day it appears.
// Quoted text (a commit message that names one), comments, quoted heredocs, and
// words after the command word (`echo X_SKIP=1`) are not assignments and are not
// refused.
package waiveenv

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/go-gitsafe/gitsafe/shellcmd"
)

// Advice is appended to every refusal.
const Advice = `A gate that refuses is telling you something is wrong: fix what it names.
If the gate itself is wrong, file it with ghissue and wait for the fix; do not
set a waiver or a skip to get past it, in any position (after cd, behind env, in
a subshell, in bash -c, exported). The refusal has no escape.`

// Finding is one assignment of a waiver variable.
type Finding struct {
	Var   string // the variable's name
	Match string // the word as typed
}

// Found reports whether a waiver assignment was found.
func (f Finding) Found() bool { return f.Var != "" }

// Why is the reason, in a sentence.
func (f Finding) Why() string {
	return "it sets " + f.Var + ", a variable that waives or skips a fleet gate"
}

// String points at the text.
func (f Finding) String() string { return fmt.Sprintf("It matched `%s`", f.Match) }

var (
	nameRe   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*_(SKIP|WAIVE|WAIVER)$`)
	assignRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=`)
)

// IsWaiverName reports whether name is the name of a waiver or skip variable.
func IsWaiverName(name string) bool { return nameRe.MatchString(name) }

type word struct {
	raw    string // as typed, quotes included
	text   string // quotes removed
	single bool   // holds a single-quoted part: no substitution happens in it
	// expands is set when bash will expand part of the word at run time: an
	// unquoted or double-quoted $ (a variable, a command substitution) or a
	// backtick. A word that expands is not what it looks like here.
	expands bool
}

// Word is a word of a simple command as another rule reads it.
type Word struct {
	Text    string // quotes removed, $'...' decoded
	Expands bool   // bash expands part of it at run time, so Text is not its value
}

// wrappers run the words after them as a command; the assignment they take (env)
// or pass on (the rest) still reaches the program.
var wrappers = map[string]bool{
	"sudo": true, "timeout": true, "nice": true, "nohup": true, "env": true,
	"command": true, "exec": true, "time": true, "builtin": true, "stdbuf": true,
	"ionice": true, "xargs": true, "doas": true, "setsid": true,
	"if": true, "then": true, "else": true, "elif": true, "do": true,
	"while": true, "until": true, "!": true, "{": true, "}": true,
}

// valueFlags take the next word as their value.
var valueFlags = map[string]bool{
	"-u": true, "-g": true, "-h": true, "-p": true, "-C": true, "-D": true,
	"-R": true, "-T": true, "-U": true, "-s": true, "-k": true, "-n": true,
	"-S": true, "-I": true, "-P": true, "-d": true, "-E": true, "-L": true,
	"-a": true, "-c": true, "-i": true, "-o": true, "-e": true,
}

var declarers = map[string]bool{"export": true, "declare": true, "typeset": true, "readonly": true, "local": true}

var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true}

// Check parses cmd and returns the first waiver assignment, or a zero Finding.
func Check(cmd string) Finding {
	return check(shellcmd.StripQuotedHeredocs(cmd))
}

func check(cmd string) Finding {
	for _, words := range commands(cmd) {
		if f := scan(words); f.Found() {
			return f
		}
		for _, w := range words {
			if w.single || !(strings.Contains(w.raw, "$(") || strings.Contains(w.raw, "`")) {
				continue
			}
			inner := strings.NewReplacer("$(", " ; ", "`", " ; ", ")", " ; ", `"`, " ").Replace(w.raw)
			if f := check(inner); f.Found() {
				return f
			}
		}
	}
	return Finding{}
}

func scan(ws []word) Finding {
	afterEnv, duration := false, false
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		if m := assignRe.FindStringSubmatch(w.raw); m != nil {
			if IsWaiverName(m[1]) {
				return Finding{Var: m[1], Match: w.raw}
			}
			continue
		}
		base := w.text
		if j := strings.LastIndex(base, "/"); j >= 0 {
			base = base[j+1:]
		}
		switch {
		case declarers[base]:
			for _, r := range ws[i+1:] {
				if m := assignRe.FindStringSubmatch(r.text); m != nil && IsWaiverName(m[1]) {
					return Finding{Var: m[1], Match: r.raw}
				}
			}
			return Finding{}
		case base == "eval":
			rest := make([]string, 0, len(ws))
			for _, r := range ws[i+1:] {
				rest = append(rest, r.text)
			}
			return check(strings.Join(rest, " "))
		case shells[base]:
			for _, r := range ws[i+1:] {
				if strings.ContainsAny(r.text, " \t\n") {
					if f := check(r.text); f.Found() {
						return f
					}
				}
			}
			return Finding{}
		case wrappers[base]:
			if base == "env" {
				afterEnv = true
			}
			duration = base == "timeout"
			// Options and their values, then the next word is re-read.
			for i+1 < len(ws) && strings.HasPrefix(ws[i+1].raw, "-") && len(ws[i+1].raw) > 1 {
				i++
				if valueFlags[ws[i].raw] && i+1 < len(ws) {
					i++
				}
			}
			if duration && i+1 < len(ws) && !assignRe.MatchString(ws[i+1].raw) {
				i++
			}
			continue
		case afterEnv:
			if m := assignRe.FindStringSubmatch(w.text); m != nil {
				if IsWaiverName(m[1]) {
					return Finding{Var: m[1], Match: w.raw}
				}
				continue
			}
			return Finding{}
		default:
			return Finding{}
		}
	}
	return Finding{}
}

// Commands splits a command line into its simple commands, each as the list of
// its words with the quotes removed. Comments and quoted heredoc bodies are
// dropped. It is the parse [Check] uses, exported so that another rule reads
// the line the same way instead of answering "what does this command run?" on
// its own.
func Commands(cmd string) [][]string {
	var out [][]string
	for _, ws := range commands(shellcmd.StripQuotedHeredocs(cmd)) {
		texts := make([]string, len(ws))
		for i, w := range ws {
			texts[i] = w.text
		}
		out = append(out, texts)
	}
	return out
}

// Words is [Commands] with, for each word, whether bash expands part of it at
// run time.
func Words(cmd string) [][]Word {
	var out [][]Word
	for _, ws := range commands(shellcmd.StripQuotedHeredocs(cmd)) {
		words := make([]Word, len(ws))
		for i, w := range ws {
			words[i] = Word{Text: w.text, Expands: w.expands}
		}
		out = append(out, words)
	}
	return out
}

// skipSingle returns the index of the quote closing the single-quoted text
// whose first character is at i (or len(rs)).
func skipSingle(rs []rune, i int) int {
	for i < len(rs) && rs[i] != '\'' {
		i++
	}
	return i
}

// skipDouble returns the index of the quote closing the double-quoted text whose
// first character is at i (or len(rs)); a substitution inside is skipped whole.
func skipDouble(rs []rune, i int) int {
	for i < len(rs) && rs[i] != '"' {
		switch {
		case rs[i] == '\\':
			i++
		case rs[i] == '$' && i+1 < len(rs) && rs[i+1] == '(':
			i = skipSubst(rs, i)
		case rs[i] == '`':
			i = skipTick(rs, i)
		}
		i++
	}
	return i
}

// skipSubst returns the index of the ) closing the $( at i (or len(rs)-1).
func skipSubst(rs []rune, i int) int {
	depth := 1
	for i += 2; i < len(rs); i++ {
		switch rs[i] {
		case '\\':
			i++
		case '\'':
			i = skipSingle(rs, i+1)
		case '"':
			i = skipDouble(rs, i+1)
		case '`':
			i = skipTick(rs, i)
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(rs) - 1
}

// skipTick returns the index of the backtick closing the one at i (or len(rs)-1).
func skipTick(rs []rune, i int) int {
	for i++; i < len(rs); i++ {
		if rs[i] == '\\' {
			i++
		} else if rs[i] == '`' {
			return i
		}
	}
	return len(rs) - 1
}

// ansiC decodes the body of a $'...' word, whose first character is at i, as
// bash does (Bash manual, "ANSI-C Quoting"). It returns the bytes and the index
// of the closing quote (or len(rs)). A NUL ends the value, as it does in bash.
func ansiC(rs []rune, i int) ([]byte, int) {
	var out []byte
	nul := false
	put := func(b ...byte) {
		for _, c := range b {
			if c == 0 {
				nul = true
			}
			if !nul {
				out = append(out, c)
			}
		}
	}
	digits := func(j, max, base int) (v, n int) {
		for n < max && j+n < len(rs) {
			d := strings.IndexRune("0123456789abcdef", toLower(rs[j+n]))
			if d < 0 || d >= base {
				break
			}
			v = v*base + d
			n++
		}
		return v, n
	}
	for ; i < len(rs) && rs[i] != '\''; i++ {
		c := rs[i]
		if c != '\\' || i+1 >= len(rs) {
			put([]byte(string(c))...)
			continue
		}
		i++
		e := rs[i]
		switch {
		case e == 'a':
			put(7)
		case e == 'b':
			put(8)
		case e == 'e' || e == 'E':
			put(27)
		case e == 'f':
			put(12)
		case e == 'n':
			put('\n')
		case e == 'r':
			put('\r')
		case e == 't':
			put('\t')
		case e == 'v':
			put(11)
		case e == '\\' || e == '\'' || e == '"' || e == '?':
			put(byte(e))
		case e >= '0' && e <= '7':
			v, n := digits(i, 3, 8)
			put(byte(v))
			i += n - 1
		case e == 'x':
			if v, n := digits(i+1, 2, 16); n > 0 {
				put(byte(v))
				i += n
			} else {
				put('\\', 'x')
			}
		case e == 'u' || e == 'U':
			max := 4
			if e == 'U' {
				max = 8
			}
			if v, n := digits(i+1, max, 16); n > 0 {
				put([]byte(string(rune(v)))...)
				i += n
			} else {
				put('\\', byte(e))
			}
		case e == 'c' && i+1 < len(rs):
			i++
			put(byte(rs[i]) & 0x1f)
		default:
			put('\\')
			put([]byte(string(e))...)
		}
	}
	return out, i
}

func toLower(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + 'a' - 'A'
	}
	return r
}

// commands splits cmd into simple commands at unquoted ; & | ( ) ` and newlines,
// dropping comments, and cuts each into words that remember their quoting.
func commands(cmd string) [][]word {
	var out [][]word
	var cur []word
	var raw, text strings.Builder
	single, inWord, expands := false, false, false
	flushWord := func() {
		if inWord {
			cur = append(cur, word{raw: raw.String(), text: text.String(), single: single, expands: expands})
		}
		raw.Reset()
		text.Reset()
		single, inWord, expands = false, false, false
	}
	endCommand := func() {
		flushWord()
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur = nil
	}
	// A command substitution inside double quotes runs a command: it is cut out
	// and read as commands of its own (Bash manual, "Double Quotes": $ and `
	// keep their meaning inside them).
	var hoisted [][]word
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs) && rs[i+1] == '\n':
			// A line continuation: the pair is removed (Bash manual, "Escape
			// Character").
			i++
		case c == '$' && i+1 < len(rs) && rs[i+1] == '\'':
			// ANSI-C quoting: the word is the decoded text, never expanded.
			inWord, single = true, true
			body, end := ansiC(rs, i+2)
			raw.WriteString(string(rs[i:min(end+1, len(rs))]))
			text.Write(body)
			i = end
		case c == '$' && i+1 < len(rs) && rs[i+1] == '"':
			// Locale translation: the same as the double quotes without the $.
			raw.WriteRune(c)
		case c == '\\' && i+1 < len(rs):
			inWord = true
			raw.WriteRune(c)
			raw.WriteRune(rs[i+1])
			text.WriteRune(rs[i+1])
			i++
		case c == '\'':
			inWord, single = true, true
			raw.WriteRune(c)
			i++
			for ; i < len(rs) && rs[i] != '\''; i++ {
				raw.WriteRune(rs[i])
				text.WriteRune(rs[i])
			}
			if i < len(rs) {
				raw.WriteRune('\'')
			}
		case c == '"':
			inWord = true
			raw.WriteRune(c)
			i++
			for ; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) {
					raw.WriteRune(rs[i])
					i++
					if rs[i] == '\n' {
						raw.WriteRune(rs[i])
						continue
					}
				} else if rs[i] == '$' || rs[i] == '`' {
					expands = true
					if end := skipSubstAt(rs, i); end > i {
						hoisted = append(hoisted, commands(substBody(rs, i, end))...)
						raw.WriteString(string(rs[i : end+1]))
						text.WriteString(string(rs[i : end+1]))
						i = end
						continue
					}
				}
				raw.WriteRune(rs[i])
				text.WriteRune(rs[i])
			}
			if i < len(rs) {
				raw.WriteRune('"')
			}
		case c == ' ' || c == '\t':
			flushWord()
		case c == '#' && !inWord:
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			i--
		case c == '&' && (i > 0 && (rs[i-1] == '>' || rs[i-1] == '<') || i+1 < len(rs) && rs[i+1] == '>'):
			// The & of a descriptor duplication (2>&1) or of &> is part of a
			// redirection, not the end of a command.
			inWord = true
			raw.WriteRune(c)
			text.WriteRune(c)
		case c == '\n' || c == ';' || c == '&' || c == '|' || c == '(' || c == ')' || c == '`':
			endCommand()
		default:
			inWord = true
			// An unquoted $, glob character or brace list is rewritten by the
			// shell before the program runs (Bash manual, "Shell Expansions").
			if c == '$' || c == '*' || c == '?' || c == '[' && strings.Trim(text.String(), "[") != "" ||
				c == ',' && strings.Contains(text.String(), "{") ||
				c == '.' && strings.HasSuffix(text.String(), ".") && strings.Contains(text.String(), "{") {
				expands = true
			}
			raw.WriteRune(c)
			text.WriteRune(c)
		}
	}
	endCommand()
	return append(out, hoisted...)
}

// skipSubstAt returns the index closing the substitution that opens at i ($( or
// a backtick), or i when none opens there.
func skipSubstAt(rs []rune, i int) int {
	switch {
	case rs[i] == '`':
		return skipTick(rs, i)
	case rs[i] == '$' && i+1 < len(rs) && rs[i+1] == '(':
		return skipSubst(rs, i)
	}
	return i
}

// substBody is the command text between the delimiters of the substitution at
// rs[i:end+1]; inside backticks, \` \\ and \$ are unescaped first.
func substBody(rs []rune, i, end int) string {
	if rs[i] == '$' {
		if rs[end] != ')' {
			return string(rs[i+2 : end+1])
		}
		return string(rs[i+2 : end])
	}
	body := rs[i+1 : end]
	if rs[end] != '`' {
		body = rs[i+1 : end+1]
	}
	var b strings.Builder
	for j := 0; j < len(body); j++ {
		if body[j] == '\\' && j+1 < len(body) && (body[j+1] == '`' || body[j+1] == '\\' || body[j+1] == '$') {
			j++
		}
		b.WriteRune(body[j])
	}
	return b.String()
}
