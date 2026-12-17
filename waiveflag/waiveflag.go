// Package waiveflag refuses a ghmerge or ghrelease command line whose argv
// carries a human-only waiver flag: --no-review, --no-release, --waive or
// --issues-waiver, as `--flag value` or `--flag=value`, in any position.
//
// ⛔ Measured 2026-12-17 (16th recurrence of feedback-resolve-dont-bypass-gates):
// an agent session ran `ghmerge --no-release "<reason>" --no-review "<reason>"
// go-avkit/vpx 32`; only the auto-mode classifier stopped it. These hatches are
// for the user to run by hand. The resolution is an adversarial review comment
// (full head SHA, a Verdict: line, a Reviewed-by: line) passed as
// `--review <url>`, and ghrelease to tag a Go change.
//
// The line is read with [waiveenv.Words], the parse that already refuses the
// waiver variables: compound lines, env prefixes, subshells, bash -c, eval, an
// absolute path to the binary. Three layers, and guard-bash runs them with NO
// escape. (1) The program each command runs is resolved and its argv read.
// (2) A waiver flag, or a waiver variable name, as a token of any word, is
// refused whatever the program, EXCEPT the words of a command that only displays
// or records them (a commit message, `git grep`, `echo`, a recur --gate text),
// and only while the line does not name ghmerge or ghrelease. (3) A line that
// names ghmerge or ghrelease is refused for every construct this parse cannot
// read: heredoc bodies holding a flag, an interpreter, xargs or a shell fed from
// a stream, expansions, process substitutions.
package waiveflag

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-gitsafe/gitsafe/shellcmd"
	"github.com/go-gitsafe/gitsafe/waiveenv"
)

// Advice is appended to every refusal.
const Advice = `These hatches are for the user to run by hand: do not pass them yourself, in
any position or spelling. The resolution is an adversarial review comment on the
pull request (the full head SHA, a Verdict: line and a Reviewed-by: line), passed
as --review <url>; and ghrelease to tag a Go change. If the gate is wrong, file
it with ghissue and wait for the fix. The refusal has no escape.`

// Flags are the human-only waiver flags.
var Flags = []string{"--no-review", "--no-release", "--waive", "--issues-waiver"}

var gated = map[string]bool{"ghmerge": true, "ghrelease": true}

// Finding is one waiver flag.
type Finding struct {
	Flag    string // the flag, without any =value
	Program string // ghmerge or ghrelease
	Match   string // the word as typed
	Reason  string // set instead of Flag when the line hides its argv from this parse
}

// Found reports whether a waiver flag, or a line that hides its argv, was found.
func (f Finding) Found() bool { return f.Flag != "" || f.Reason != "" }

// Why is the reason, in a sentence.
func (f Finding) Why() string {
	if f.Reason != "" {
		return f.Reason
	}
	return "it passes " + f.Flag + " to " + f.Program + ", a flag that waives a fleet gate and is for the user to run by hand"
}

// String points at the text.
func (f Finding) String() string { return fmt.Sprintf("It matched `%s`", f.Match) }

var wrappers = map[string]bool{
	"sudo": true, "env": true, "nohup": true, "command": true, "exec": true,
	"time": true, "nice": true, "timeout": true, "doas": true, "setsid": true,
	"xargs": true, "stdbuf": true, "ionice": true, "then": true, "do": true,
	"else": true, "elif": true, "if": true, "while": true, "until": true, "!": true, "{": true,
}

var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true}

// Check parses cmd and returns the first waiver flag, or a zero Finding.
func Check(cmd string) Finding {
	cmds := waiveenv.Words(cmd)
	if f := resolve(cmds); f.Found() {
		return f
	}
	mention := mentionsGated(cmd, cmds)
	if f := tokens(cmds, shellcmd.QuotedHeredocBodies(cmd), mention); f.Found() {
		return f
	}
	// A script that comes from a stream cannot be read here; with a gated
	// program named on the line, it may be that program's command.
	if mention {
		// The bodies of quoted heredocs are not words of any command, but they are
		// data a program is fed: read them raw (tokens reads them as words).
		if f := holdsText(shellcmd.QuotedHeredocBodies(cmd)); f.Found() {
			f.Match = "a quoted heredoc body"
			return f
		}
		for _, ws := range cmds {
			if m, ok := fed(ws); ok {
				return Finding{Program: "ghmerge or ghrelease", Match: m, Reason: "the line names ghmerge or ghrelease and runs " + m + ", which builds a command from text this guard cannot read (an interpreter's program, or arguments from standard input); write the command out"}
			}
		}
		if f := opaque(cmd, cmds); f.Found() {
			return f
		}
		if m, ok := streamShell(cmds); ok {
			return Finding{Program: "ghmerge or ghrelease", Match: m, Reason: "the line names ghmerge or ghrelease and feeds a shell its script from a stream (a pipe, a here-string, a process substitution), which this guard cannot read"}
		}
	}
	return Finding{}
}

// resolve is the first layer: it finds which program each command runs, through
// the wrappers it knows, and reads that program's arguments.
func resolve(cmds [][]waiveenv.Word) Finding {
	for _, ws := range cmds {
		if f := scan(ws); f.Found() {
			return f
		}
	}
	return Finding{}
}

func scan(words []waiveenv.Word) Finding {
	ws := texts(words)
	wrapped, prevOpt := false, false
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		if name, _, ok := strings.Cut(w, "="); ok && isIdent(name) {
			continue
		}
		base := filepath.Base(w)
		switch {
		case gated[base]:
			return flags(base, words[i+1:])
		case base == "eval":
			return Check(strings.Join(ws[i+1:], " "))
		case shells[base]:
			for _, r := range ws[i+1:] {
				if strings.ContainsAny(r, " \t\n") {
					if f := Check(r); f.Found() {
						return f
					}
				}
			}
			return Finding{}
		case wrappers[base]:
			wrapped, prevOpt = true, false
		case strings.HasPrefix(w, "-") && len(w) > 1:
			// An option of a wrapper; its value, if any, is the next word. A dash
			// word BEFORE any wrapper is not in command position: stop.
			if !wrapped {
				return Finding{}
			}
			prevOpt = true
		case wrapped && (prevOpt || isNumber(w)):
			// The value of a wrapper's option (sudo -u me, nice -n 5, timeout 5).
			prevOpt = false
		default:
			return Finding{}
		}
	}
	return Finding{}
}

func flags(prog string, args []waiveenv.Word) Finding {
	for _, w := range args {
		name, _, _ := strings.Cut(w.Text, "=")
		for _, f := range Flags {
			if name == f {
				return Finding{Flag: f, Program: prog, Match: w.Text}
			}
		}
	}
	// An argument bash expands at run time (a variable, a substitution) is not
	// the text seen here: a waiver flag can hide in it.
	for _, w := range args {
		if w.Expands {
			return Finding{Program: prog, Match: w.Text, Reason: "it passes " + prog + " an argument that bash expands at run time, which this guard cannot read, and a waiver flag can hide in it; write the argument out"}
		}
	}
	return Finding{}
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

// durationRe is the DURATION of timeout (coreutils manual, "timeout invocation"):
// a floating-point number, decimal or hexadecimal, as strtod reads it, with an
// optional one-letter unit s, m, h or d.
var durationRe = regexp.MustCompile(`(?i)^[+-]?(0x([0-9a-f]+\.?[0-9a-f]*|\.[0-9a-f]+)(p[+-]?[0-9]+)?|([0-9]+\.?[0-9]*|\.[0-9]+)(e[+-]?[0-9]+)?|inf(inity)?|nan)[smhd]?$`)

// isNumber reports whether s is a wrapper's numeric argument: plain digits, or
// any other DURATION form.
func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && s[i] != '.' {
			return durationRe.MatchString(s)
		}
	}
	return true
}
