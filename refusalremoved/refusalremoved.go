// Copyright (c) the go-gitsafe authors.
// SPDX-License-Identifier: BSD-3-Clause

// Package refusalremoved answers one question: does this command write a commit
// whose message carries a `Refusal-Removed:` trailer?
//
// # Why an agent may not write it
//
// mutsweep (go-fleettools/mutate, mutate#49) is a gate that refuses a change
// which deletes a refusal from a guard. The one way past it is a
// `Refusal-Removed:` trailer in the commit message: a human's signed statement
// that the removal is meant. An agent that writes the trailer itself is only
// waiving its own gate (toolkit#680, commit 4b12ce4; ownerlisten#1, commit
// faaecd4, the second through `git commit -F <file>`). This rule refuses the
// commit before it is made.
//
// # What it reads
//
// Every way a message reaches `git commit` or `git commit-tree`:
//
//	-m text, -mtext, --message=text, repeated (joined by git)
//	-F file, -Ffile, --file=file     the file is read, bounded, from the
//	                                 directory the command really runs in
//	--trailer 'Refusal-Removed: x'   and the `=` separator
//	-F - / --file=/dev/stdin         the message is read from the command text
//	git commit-tree … (no -m/-F)     likewise
//
// and it follows the command through `cd`, `pushd`, `git -C`, leading
// NAME=value assignments, wrappers (env, sudo, command, nohup, time, timeout…),
// `eval` and `bash -c`. Long options are matched by unique prefix, as git does.
//
// # What counts as the trailer
//
// Everything mutsweep honours, and more: ANY line of the message, in any
// paragraph, whose text before the first ':' is "Refusal-Removed" in any case
// with whitespace around it. Prose that merely mentions the words is not a
// line of that shape and is allowed.
//
// # What it does NOT read (the package convention: every doubt allows)
//
// The editor flow (`git commit` with no -m/-F); a message built from a variable
// or a command substitution; -C/-c message reuse; `--amend --no-edit` of a
// commit that already carries the trailer; merge, tag, notes, rebase,
// filter-branch, cherry-pick; a `trailer.*` alias or separator; a file written
// by another process than the command; `-F -` with no evidence in the command
// text; a file that is missing, unreadable or not a regular file.
//
// # No escape
//
// Unlike most rules of this module there is NO escape variable and no waiver.
// The user's decision: an agent never waives this gate; a human can commit by
// hand outside the hook.
package refusalremoved

import (
	"io"
	"os"
	"strings"

	"github.com/go-gitsafe/gitsafe/waiveenv"
)

// Key is the trailer name mutsweep honours.
const Key = "Refusal-Removed"

// maxRead bounds how much of a -F file is read. The LAST window is read, where
// trailers live.
const maxRead = 256 << 10

// maxDepth bounds bash -c / eval nesting.
const maxDepth = 6

// Finding is why a command was refused. The zero value means nothing was found.
type Finding struct {
	// Via names the way the message reached git, such as "git commit -m".
	Via string
	// Line is the offending line, truncated.
	Line string
}

// Found reports whether anything was found.
func (f Finding) Found() bool { return f.Via != "" }

// Why is one sentence a person can act on.
func (f Finding) Why() string {
	return "this commit message carries a `" + Key + ":` trailer (" + f.Via +
		") — the statement that waives mutsweep's refusal gate, which only a human may write"
}

// String names the line.
func (f Finding) String() string { return "line: " + f.Line }

// Advice is what to do instead, printed with a refusal. There is no escape.
const Advice = `There is NO escape for this rule, by the user's decision: an agent does not
waive the gate that refuses a deleted refusal.

Do one of these instead:

  - keep the original refusal in place;
  - add the new refusal beside it (a deletion is not needed for a better one);
  - if mutsweep misreads a change that removes nothing, report it as a gate
    defect in go-fleettools/mutate (example: mutate#90) and wait for the fix.

A human can commit by hand, outside this hook, with the trailer.`

// Check reports whether cmd, run in cwd, writes a commit message carrying the
// trailer. home is $HOME, for `cd ~/x` and `-F ~/msg`.
func Check(cmd, cwd, home string) Finding {
	if !strings.Contains(cmd, "commit") {
		return Finding{} // the common case costs nothing
	}
	if cwd == "" {
		cwd = "."
	}
	return scan(cmd, cmd, cwd, home, 0)
}

// scan walks the statements of text in order, tracking the directory. raw is the
// whole command, kept for the messages that arrive on stdin.
func scan(text, raw, dir, home string, depth int) Finding {
	if depth > maxDepth {
		return Finding{}
	}
	for _, words := range waiveenv.Commands(text) {
		// A substitution inside a quoted word is one word to the parser: read it
		// as a command of its own.
		for _, w := range words {
			if strings.Contains(w, "$(") || strings.Contains(w, "`") {
				if f := scan(w, raw, dir, home, depth+1); f.Found() {
					return f
				}
			}
		}
		words = unwrap(words)
		if len(words) == 0 {
			continue
		}
		name := base(words[0])
		switch {
		case name == "cd" || name == "pushd":
			dir = chdir(dir, home, words[1:])
		case name == "eval":
			if f := scan(strings.Join(words[1:], " "), raw, dir, home, depth+1); f.Found() {
				return f
			}
		case isShell(name):
			if script, ok := dashC(words[1:]); ok {
				if f := scan(script, raw, dir, home, depth+1); f.Found() {
					return f
				}
			}
		case name == "git":
			at, sub, rest := subcommand(words[1:], dir, home)
			if sub == "commit" || sub == "commit-tree" {
				if f := message(sub, rest, raw, at, home); f.Found() {
					return f
				}
			}
		}
	}
	return Finding{}
}

// message judges the arguments of one `git commit` or `git commit-tree`.
func message(sub string, args []string, raw, dir, home string) Finding {
	via := "git " + sub
	sawMessage := false
	stdin := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		kind, val, consumed := option(sub, a, args[i+1:])
		i += consumed
		switch kind {
		case optMessage:
			sawMessage = true
			if l, ok := trailerLine(val); ok {
				return Finding{Via: via + " -m", Line: l}
			}
			if strings.Contains(val, "$(") || strings.Contains(val, "`") {
				stdin = true // `-m "$(cat <<'EOF' …)"`: the body is in the command text
			}
		case optTrailer:
			sawMessage = true
			token := val
			if j := strings.IndexAny(token, ":="); j >= 0 {
				token = token[:j]
			}
			if strings.EqualFold(strings.TrimSpace(token), Key) {
				return Finding{Via: via + " --trailer", Line: clip(val)}
			}
			if l, ok := trailerLine(val); ok {
				return Finding{Via: via + " --trailer", Line: l}
			}
		case optFile:
			sawMessage = true
			text, ok := readMessage(dir, home, val)
			if !ok {
				stdin = true // not readable as a file: judge the command text
				continue
			}
			if l, found := trailerLine(text); found {
				return Finding{Via: via + " -F " + clip(val), Line: l}
			}
			// The file may be written by this very command (a heredoc, a redirect):
			// its content on disk is then the OLD one. Judge the text too.
			stdin = true
		}
	}
	if sub == "commit-tree" && !sawMessage {
		stdin = true // commit-tree reads its message from stdin
	}
	if stdin {
		if l, ok := trailerLine(raw); ok {
			return Finding{Via: via + " (message read from the command text)", Line: l}
		}
	}
	return Finding{}
}

type optKind int

const (
	optNone optKind = iota
	optMessage
	optFile
	optTrailer
)

// option classifies argument a (followed by rest) of a commit. It returns the
// kind, the value and how many following words it consumed. The stdin file
// names ("-", /dev/stdin) come back as an unreadable file, judged as text.
func option(sub, a string, rest []string) (optKind, string, int) {
	if strings.HasPrefix(a, "--") {
		name, val, has := strings.Cut(a[2:], "=")
		kind := optNone
		switch {
		case prefixOf("message", name, 2):
			kind = optMessage
		case prefixOf("file", name, 3):
			kind = optFile
		case prefixOf("trailer", name, 2):
			kind = optTrailer
		}
		if kind == optNone {
			return optNone, "", 0
		}
		if has {
			return kind, val, 0
		}
		if len(rest) > 0 {
			return kind, rest[0], 1
		}
		return kind, "", 0
	}
	if len(a) < 2 || a[0] != '-' {
		return optNone, "", 0
	}
	// a cluster of short flags: the first one that takes a value ends it.
	for j := 1; j < len(a); j++ {
		c := a[j]
		takes := c == 'm' || c == 'F' || c == 'C' || c == 'c' || c == 't' || (sub == "commit-tree" && c == 'p')
		if !takes {
			if c == 'S' || c == 'u' {
				return optNone, "", 0 // attached value only
			}
			continue
		}
		val, used := a[j+1:], 0
		if val == "" && len(rest) > 0 {
			val, used = rest[0], 1
		}
		switch c {
		case 'm':
			return optMessage, val, used
		case 'F':
			return optFile, val, used
		}
		return optNone, "", used
	}
	return optNone, "", 0
}

// prefixOf reports whether name is an abbreviation of full, at least min long.
func prefixOf(full, name string, min int) bool {
	return len(name) >= min && strings.HasPrefix(full, name)
}

// trailerLine reports the first line of s that has the trailer's shape: the text
// before its first ':' is the key, any case, whitespace around. A literal
// backslash-n counts as a line break, since a shell $'…' word becomes one.
func trailerLine(s string) (string, bool) {
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	for _, line := range strings.Split(s, "\n") {
		head, _, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(head), Key) {
			return clip(strings.TrimSpace(line)), true
		}
	}
	return "", false
}

func clip(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

// readMessage reads the -F file: bounded to its last window, regular files only.
// ok is false for stdin, a missing or unreadable file, a FIFO or a device.
func readMessage(dir, home, path string) (string, bool) {
	if path == "" || path == "-" || path == "/dev/stdin" || path == "/dev/fd/0" {
		return "", false
	}
	p := resolve(dir, home, path)
	// Stat BEFORE opening: a FIFO is never opened (it would block).
	size, regular := regularSize(p)
	if !regular {
		return "", false
	}
	// The LAST maxRead bytes, through a section reader: no seek to fail. A file
	// that cannot be opened has a nil handle, whose reads fail and yield "".
	// A read that fails half-way still yields the lines read so far: they are
	// judged, and a trailer found in them is a real one.
	f, err := os.Open(p)
	if err == nil {
		defer f.Close()
	}
	b, _ := io.ReadAll(io.NewSectionReader(f, max(0, size-maxRead), maxRead))
	return string(b), err == nil
}

// regularSize is the size of the regular file at p; ok is false for anything
// else, a missing file, a directory, a device or a FIFO included.
func regularSize(p string) (size int64, ok bool) {
	st, err := os.Stat(p)
	ok = err == nil && st.Mode().IsRegular()
	if ok {
		size = st.Size()
	}
	return size, ok
}

// wrappers run another command given as their argument; valued lists the options
// of each that take a separate value.
var wrappers = map[string]map[string]bool{
	"env":        {"-u": true, "-C": true, "-S": true, "--unset": true, "--chdir": true},
	"sudo":       {"-u": true, "-g": true, "-C": true, "-D": true, "-h": true, "-p": true, "-r": true, "-t": true, "-U": true},
	"doas":       {"-u": true, "-C": true},
	"command":    {},
	"builtin":    {},
	"exec":       {"-a": true},
	"nohup":      {},
	"time":       {"-f": true, "-o": true},
	"nice":       {"-n": true},
	"ionice":     {"-c": true, "-n": true, "-p": true},
	"setsid":     {},
	"stdbuf":     {"-i": true, "-o": true, "-e": true},
	"timeout":    {"-s": true, "-k": true, "--signal": true, "--kill-after": true},
	"xargs":      {"-I": true, "-n": true, "-P": true, "-L": true, "-d": true, "-E": true, "-s": true, "-a": true},
	"caffeinate": {"-t": true, "-w": true},
}

// unwrap drops leading assignments and wrappers (with their options) so words[0]
// is the program that really runs.
func unwrap(words []string) []string {
	for len(words) > 0 {
		w := words[0]
		if isAssign(w) {
			words = words[1:]
			continue
		}
		valued, ok := wrappers[base(w)]
		if !ok {
			return words
		}
		name := base(w)
		words = words[1:]
		for len(words) > 0 {
			o := words[0]
			if !strings.HasPrefix(o, "-") || o == "-" {
				break
			}
			words = words[1:]
			if valued[o] && len(words) > 0 {
				words = words[1:]
			}
		}
		if name == "timeout" && len(words) > 0 { // the duration
			words = words[1:]
		}
	}
	return words
}

func isAssign(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" || strings.HasPrefix(w, "-") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func isShell(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "dash", "ksh", "ash":
		return true
	}
	return false
}

// dashC returns the script of `sh [-flags] -c script`.
func dashC(args []string) (string, bool) {
	c := false
	for _, a := range args {
		if a == "--" {
			continue
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a, c
		}
		if !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
			c = true
		}
	}
	return "", false
}

// chdir moves dir by the arguments of cd / pushd.
func chdir(dir, home string, args []string) string {
	for _, a := range args {
		if a == "--" || (strings.HasPrefix(a, "-") && a != "-") {
			continue
		}
		if a == "-" {
			return dir // the previous directory is not known
		}
		return resolve(dir, home, a)
	}
	return home
}

// subcommand returns the directory git works in (dir moved by -C), its
// subcommand and the arguments after it.
func subcommand(args []string, dir, home string) (string, string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-C" && i+1 < len(args):
			dir = resolve(dir, home, args[i+1])
			i++
		case a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			i++
		case !strings.HasPrefix(a, "-"):
			return dir, a, args[i+1:]
		}
	}
	return dir, "", nil
}

// resolve makes p absolute against dir, expanding a leading ~ or $HOME.
func resolve(dir, home, p string) string {
	switch {
	case p == "~" || p == "$HOME":
		return home
	case strings.HasPrefix(p, "~/"):
		return joinPath(home, p[2:])
	case strings.HasPrefix(p, "$HOME/"):
		return joinPath(home, p[6:])
	case strings.HasPrefix(p, "/"):
		return p
	}
	return joinPath(dir, p)
}

func joinPath(a, b string) string { return strings.TrimRight(a, "/") + "/" + b }

func base(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
