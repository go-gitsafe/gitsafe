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
// The line is read with [waiveenv.Commands], the parse that already refuses the
// waiver variables: compound lines, env prefixes, subshells, bash -c, eval, an
// absolute path to the binary. Quoted text (a commit message, `echo --no-review`)
// is not a program's argv and is not refused. guard-bash runs it with NO escape.
package waiveflag

import (
	"fmt"
	"path/filepath"
	"strings"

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
}

// Found reports whether a waiver flag was found.
func (f Finding) Found() bool { return f.Flag != "" }

// Why is the reason, in a sentence.
func (f Finding) Why() string {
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
	for _, ws := range waiveenv.Commands(cmd) {
		if f := scan(ws); f.Found() {
			return f
		}
	}
	return Finding{}
}

func scan(ws []string) Finding {
	wrapped, prevOpt := false, false
	for i := 0; i < len(ws); i++ {
		w := ws[i]
		if name, _, ok := strings.Cut(w, "="); ok && isIdent(name) {
			continue
		}
		base := filepath.Base(w)
		switch {
		case gated[base]:
			return flags(base, ws[i+1:])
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

func flags(prog string, args []string) Finding {
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		for _, f := range Flags {
			if name == f {
				return Finding{Flag: f, Program: prog, Match: a}
			}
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

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && s[i] != '.' {
			return false
		}
	}
	return true
}
