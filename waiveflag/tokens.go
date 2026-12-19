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
//
// When the line does not name ghmerge or ghrelease (mention is false), the words
// of a command that only DISPLAYS or RECORDS its arguments are data, not argv
// ([dataCommand]): a commit message, a grep pattern, `echo`, a `--gate` text.
// Once the line names a gated program, nothing is exempt: the data can be fed
// to it.
func tokens(cmds [][]waiveenv.Word, heredocs string, mention bool) Finding {
	for _, ws := range cmds {
		idx := commandIndex(ws)
		exempt := !mention && dataCommand(ws, idx)
		for i, w := range ws {
			if exempt && i > idx {
				break
			}
			if f := holdsFlag(w.Text); f != "" {
				return Finding{Flag: f, Program: "any program", Match: w.Text}
			}
			if nameTokenRe.MatchString(w.Text) {
				return Finding{Program: "any program", Match: w.Text, Reason: "the line holds the name of a waiver variable as a token; whatever program it is for, a waiver is for a human to give, not for this line"}
			}
		}
	}
	// The bodies of quoted heredocs are not words of any command, but they are
	// data a gated program can be fed: with one named, read them as words too
	// (Check reads the same text raw).
	if mention {
		if f := tokens(waiveenv.Words(heredocs), "", false); f.Found() {
			f.Match = "a quoted heredoc body"
			return f
		}
	}
	return Finding{}
}

// holdsText is the token rule on one piece of text.
func holdsText(text string) Finding {
	if f := holdsFlag(text); f != "" {
		return Finding{Flag: f, Program: "any program", Match: text}
	}
	if nameTokenRe.MatchString(text) {
		return Finding{Program: "any program", Match: text, Reason: "the line holds the name of a waiver variable as a token; whatever program it is for, a waiver is for a human to give, not for this line"}
	}
	return Finding{}
}

// dataPrograms only print, search or record the words they are given: they run
// none of them. (A program that can run a word, such as xargs, a shell or an
// interpreter, is never here.)
var dataPrograms = map[string]bool{
	"echo": true, "grep": true, "egrep": true, "fgrep": true,
	"rg": true, "recur": true, "ghissue": true, "ghpr": true, "agentsync": true,
}

// gitData are the git subcommands that read or record text without running it.
var gitData = map[string]bool{
	"log": true, "commit": true, "grep": true, "show": true, "diff": true,
	"tag": true, "blame": true, "shortlog": true, "notes": true, "add": true,
	"status": true, "branch": true,
}

// fdDupRe is a redirection that copies a descriptor (2>&1, >&2, 2>&-): it
// writes no file.
var fdDupRe = regexp.MustCompile(`^[0-9]*>&[0-9-]+$`)

// dataCommand reports whether the command whose word is at idx is one of the
// data programs, with no output redirection (a file it writes can be run later)
// and none of the options that make a search tool run a command.
func dataCommand(ws []waiveenv.Word, idx int) bool {
	if idx >= len(ws) {
		return false
	}
	if ws[idx].Expands {
		return false
	}
	rest := ws[idx+1:]
	for _, w := range rest {
		if strings.HasPrefix(strings.TrimLeft(w.Text, "0123456789&"), ">") && !fdDupRe.MatchString(w.Text) {
			return false
		}
	}
	base := filepath.Base(ws[idx].Text)
	switch {
	case base == "rg":
		for _, w := range rest {
			if strings.HasPrefix(w.Text, "--pre") {
				return false
			}
		}
		return true
	case base == "git":
		return gitDataArgs(rest)
	}
	return dataPrograms[base]
}

func gitDataArgs(rest []waiveenv.Word) bool {
	i := 0
	for ; i < len(rest); i++ {
		switch w := rest[i].Text; {
		case w == "-C":
			i++
		case w == "--no-pager" || w == "-P" || w == "--no-optional-locks":
		case strings.HasPrefix(w, "-"):
			return false // -c, --exec-path, --config-env and the rest can name a command
		default:
			if !gitData[w] {
				return false
			}
			for _, a := range rest[i+1:] {
				if a.Text == "-O" || strings.HasPrefix(a.Text, "--open-files-in-pager") || strings.HasPrefix(a.Text, "--ext-diff") {
					return false
				}
			}
			return true
		}
	}
	return false
}

// interpreterRe matches the programs that run text as a program of their own.
var interpreterRe = regexp.MustCompile(`^(python|pypy|perl|ruby|node|nodejs|deno|bun|awk|gawk|mawk|nawk|php|lua|luajit|osascript|tclsh|wish|expect|julia|Rscript|groovy|jshell)[0-9.]*$`)

// feeders are the programs that build a command from their standard input.
var feeders = map[string]bool{"xargs": true, "parallel": true}

// fed reports whether, on a line that names a gated program, the command is an
// interpreter (a flag can be assembled inside its program text), or a feeder
// (xargs, parallel) whose target is a gated program, a shell or an interpreter
// (its arguments come from standard input or a heredoc this parse does not
// follow).
func fed(ws []waiveenv.Word) (string, bool) {
	feeder, prevOpt := false, false
	for i := commandIndex(ws); i < len(ws); i++ {
		w := ws[i].Text
		if name, _, ok := strings.Cut(w, "="); ok && isIdent(name) {
			continue
		}
		base := filepath.Base(w)
		switch {
		case interpreterRe.MatchString(base):
			return w, true
		case feeders[base]:
			feeder, prevOpt = true, false
		case gated[base] || shells[base]:
			return w, feeder
		case wrappers[base]:
			prevOpt = false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			prevOpt = true
		case prevOpt || isNumber(w):
			prevOpt = false
		default:
			return "", false
		}
	}
	return "", false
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
