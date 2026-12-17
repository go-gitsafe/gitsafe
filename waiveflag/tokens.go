package waiveflag

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-gitsafe/gitsafe/waiveenv"
)

// The two layers below do not resolve which program a line runs: they refuse the
// line by what it holds, whatever the program in front of it.

// nameTokenRe finds a waiver environment variable name delimited as a token (the
// same shape as waiveenv.IsWaiverName).
var nameTokenRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])[A-Z][A-Z0-9_]*_(?:SKIP|WAIVE|WAIVER)(?:$|[^A-Za-z0-9_])`)

func isFlagChar(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// holdsFlag returns the waiver flag that text holds as a token, if any: the flag
// delimited on both sides by something that is not part of a longer option name.
func holdsFlag(text string) string {
	for _, f := range Flags {
		for from := 0; ; {
			i := strings.Index(text[from:], f)
			if i < 0 {
				break
			}
			i += from
			end := i + len(f)
			if (i == 0 || !isFlagChar(text[i-1])) && (end == len(text) || !isFlagChar(text[end])) {
				return f
			}
			from = i + 1
		}
	}
	return ""
}

// tokens refuses any word of any command that holds a waiver flag or a waiver
// variable name as a token, after the quote and escape decoding of
// [waiveenv.Words]: a word with spaces (a script handed to a shell, a string
// handed to a program) is searched whole, and a brace list holds its members.
func tokens(cmds [][]waiveenv.Word) Finding {
	for _, ws := range cmds {
		for _, w := range ws {
			if f := holdsFlag(w.Text); f != "" {
				return Finding{Flag: f, Program: "any program", Match: w.Text}
			}
			if nameTokenRe.MatchString(w.Text) {
				return Finding{Program: "any program", Match: w.Text, Reason: "the line holds the name of a waiver variable as a token; whatever program it is for, a waiver is for a human to give, not for this line"}
			}
		}
	}
	return Finding{}
}

// passes are the programs that run another program, or a script, that they are
// given as words.
var passes = map[string]bool{
	"eval": true, "builtin": true, "coproc": true, "noglob": true, "caffeinate": true,
	"find": true, "source": true, ".": true, "tcsh": true, "csh": true, "fish": true,
	"python": true, "python3": true, "perl": true, "ruby": true, "node": true,
}

func passesWords(base string) bool {
	return passes[base] || wrappers[base] || shells[base]
}

// isRedirect reports whether w opens with a redirection operator (an optional
// file descriptor, then < or >).
func isRedirect(w string) bool {
	return strings.HasPrefix(strings.TrimLeft(w, "0123456789"), "<") || strings.HasPrefix(strings.TrimLeft(w, "0123456789"), ">")
}

// opaque, applied to a line that names ghmerge or ghrelease, refuses the
// constructs this guard cannot read statically: a process substitution, an
// expansion or a glob in the position of the program, and an expansion in the
// words of a program that runs another.
func opaque(cmd string, cmds [][]waiveenv.Word) Finding {
	if strings.Contains(cmd, "<(") || strings.Contains(cmd, ">(") {
		return Finding{Program: "ghmerge or ghrelease", Match: "process substitution", Reason: "the line names ghmerge or ghrelease and holds a process substitution, whose command this guard cannot read"}
	}
	for _, ws := range cmds {
		idx := commandIndex(ws)
		if idx >= len(ws) {
			continue
		}
		c := ws[idx]
		if c.Expands || strings.HasPrefix(c.Text, "=") {
			return Finding{Program: "ghmerge or ghrelease", Match: c.Text, Reason: "the line names ghmerge or ghrelease and builds the name of a program at run time (a variable, a substitution, a glob, a brace list, zsh =name), which this guard cannot read; write the program out"}
		}
		if !passesWords(filepath.Base(c.Text)) {
			continue
		}
		for _, w := range ws[idx+1:] {
			if w.Expands {
				return Finding{Program: "ghmerge or ghrelease", Match: w.Text, Reason: "the line names ghmerge or ghrelease and hands " + c.Text + " a word that bash expands at run time (eval, bash -c, env, xargs and the like run it as a command), which this guard cannot read; write it out"}
			}
		}
	}
	return Finding{}
}

// commandIndex returns the index of the command word: past the variable
// assignments and the redirections that may open a command.
func commandIndex(ws []waiveenv.Word) int {
	i := 0
	for i < len(ws) {
		w := ws[i].Text
		if name, _, ok := strings.Cut(w, "="); ok && isIdent(name) {
			i++
			continue
		}
		if isRedirect(w) {
			i++
			if strings.ContainsRune("<>&", rune(w[len(w)-1])) {
				i++ // a bare operator takes the next word as its operand
			}
			continue
		}
		break
	}
	return i
}
