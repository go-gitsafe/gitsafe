// Package cloneroot answers one question: does this command LIST the durable
// clone root instead of naming a clone in it?
//
// ~/Documents/VCS/GIT/localhost is shared by about 25 sessions and holds
// thousands of entries. On 2026-12-13, twice in two hours, a session looked for
// one clone by searching the root: at 01:04 `ls -d <root>/go-zpkg-*` put about
// 20 000 truncated characters into the context, and at 03:01 the same mistake
// came back as `find <root> -maxdepth 1 -type d -name 'go-zpkg-recipes*'`,
// which printed about 170 paths for one wanted clone.
//
// A truncated listing is a WRONG answer, not only an expensive one (the name
// looked for may be in the part that was cut), and the listing shows clones
// other sessions are working in, which invites writing into someone else's
// working copy. The path of a clone is NAMED, not searched: it follows the
// <org>-<repo>[-topic] convention.
//
// # What it refuses — two shapes, only these
//
//	(a) a word that is a path under the root whose FIRST segment below the
//	    root holds an UNQUOTED glob metacharacter (* ? [):
//	        ls -d <root>/go-zpkg-*     stat <root>/go-*/     cat <root>/*/.git/HEAD
//	(b) find or fd whose directory operand is the root itself or an ancestor of
//	    it: find -name/-iname/-path/-ipath/-wholename/-iwholename/-lname/-ilname
//	    holding a metacharacter, find -regex/-iregex (any), and fd with ANY
//	    pattern or NONE (fd matches a substring, so a bare prefix is a search
//	    and no pattern lists everything).
//
// # How a command is read
//
// The text is tokenised the way the shell reads it, to the extent a text
// matcher can: quotes are removed (and remembered: a quoted `*` or `?` is data
// except in a word starting with `/`, `~` or `$`; a quoted `[` is never a glob), a backslash and a backslash-newline are honoured, `$(`,
// backticks and parentheses start a new command, a comment is dropped. A word
// that holds a space inside quotes is PROSE (a commit message, a `--gate`
// text, a search pattern given to another program) and is never a path. The
// command word is found through reserved words (if, then, !, {), assignments,
// and wrappers with their options (sudo -n, nice -n 5, timeout 30, env -C d,
// xargs, builtin, command), and `bash -c '…'` and `eval …` are read again.
// The root is recognised under ~, ~user, $HOME, ${HOME}, $PWD, a variable
// assigned earlier on the same line, an absolute path, a path relative to the
// working directory, a path to it written with globs (`~/*/VCS/GIT/*/go-*`; a
// glob that stops AT the root, `~/*/VCS/GIT/local*`, is not read),
// brace expansion, and any letter case (the usual volume is case-insensitive).
// The working directory starts at the one the caller passes ([CheckIn]) and is
// carried across the segments of ONE command line by cd and pushd.
//
// # Which shell it models
//
// zsh, the shell of the hook, where it differs from bash 3.2: a brace sequence
// takes ANY single character as an endpoint (`a{/../}b` is `a/b`; bash keeps it
// literal), and the extended-glob characters `^ ~ # ( | < ! @ +` in the first
// segment below the root are read as a glob whether or not the line sets
// extendedglob/extglob (an option set in a startup file is invisible to a
// text read). Brace expansion is made in ONE place (alternatives) and every
// operand path judges every alternative: glob words, cd/pushd/env -C and the
// directories of find/fd. /System/Volumes/Data/Users is read as /Users (the
// macOS firmlink); other aliases of the root (a mount, a bind, a symlink) are
// not.
//
// # What it does NOT hold
//
// It is a reminder about the cheap spellings, not a containment boundary: a
// denylist of spellings cannot be one. In particular it does not refuse a
// listing that names no pattern (`ls <root>`, `find <root> -type d`, `tree`,
// `du`, `rg --files`) — the WIDER listing is allowed while the narrower is
// refused — and it does not read a variable set in an earlier command line, a
// script file, a function, or the output of another program. A heredoc is read
// only when the command line also names a shell, and so is a here-string
// (`bash <<< '…'`). `cd -` returns to the directory the line left last; an
// OLDPWD set by an earlier line is unknown and the word is allowed. A bound
// that is reached REFUSES, it never allows: an `eval` nested past maxDepth, more
// than maxVars remembered paths, a brace sequence or `${…}` nesting past its
// bound. `${NAME<op>word}` is read as word for the substituting operators (`:-`
// `-` `:=` `=` `:+` `+`); `${NAME:?…}` exits and substitutes nothing; any other
// operator, a `$` inside a path segment, `[!…]` and `$'\…'` are UNKNOWN and match
// as a wildcard. A find or fd depth limit that
// stops at the root (find -maxdepth N, fd --max-depth N, N no deeper than the
// root) never lists it and is allowed. What is not held is tracked in the
// follow-up issue named in the pull request; the property that would hold it
// (a bound on what a command may print, measured where the output lands) is
// not a property of the command text.
package cloneroot

import (
	"path"
	"strconv"
	"strings"

	"github.com/go-gitsafe/gitsafe/shellcmd"
)

// Finding is why a command was refused. The zero value means nothing was found.
type Finding struct {
	Rule  string
	Match string
	Why   string
}

// Found reports whether anything was found.
func (f Finding) Found() bool { return f.Rule != "" }

// rootRel is the clone root, relative to $HOME.
const rootRel = "Documents/VCS/GIT/localhost"

// extGlobChars are the characters that make a segment a pattern only once an
// option is set: zsh `setopt extendedglob` (`^x` not x, `x~y` except, `x#`
// repeat, `<1-9>` range, `(a|b)` and `(#i)`), and bash `shopt -s extglob` or
// zsh `setopt kshglob` (`!(x)` `?(x)` `*(x)` `+(x)` `@(x)`). A line may set the
// option, or a startup file may have: the segment is read as a glob either way,
// so a plain name that holds one of them (`!`, `~`, `#`) is refused too. The
// tokenizer ends a word at `(`, so `@(a|b)` and `+(a)` reach here as the word
// that ends in their prefix `@` or `+`.
const extGlobChars = "^~#(|<!@+"

// globChars are the characters read as a glob in the first segment below the root.
const globChars = "*?[" + extGlobChars

// maxDepth bounds how many times `bash -c` and `eval` are read again.
const maxDepth = 4

// Check reports whether cmd lists the clone root under home ($HOME), from a
// working directory it does not know. With no home it cannot place the root
// and allows.
func Check(cmd, home string) Finding { return CheckIn(cmd, home, "") }

// CheckIn is Check from a known working directory (the `cwd` of the hook
// payload). An empty or relative cwd is unknown.
func CheckIn(cmd, home, cwd string) Finding {
	home = path.Clean(home)
	if home == "." || home == "/" {
		return Finding{}
	}
	c := &checker{home: home, root: path.Join(home, rootRel), vars: map[string]string{}, bud: &cmdBudget{}}
	c.rsegs = strings.Split(strings.TrimPrefix(c.root, "/"), "/")
	if strings.HasPrefix(cwd, "/") {
		c.cwd = path.Clean(cwd)
	}
	// The tokenizer's own markers (subshellOpen, subshellClose) start with a
	// NUL: a command that carries one could spell them, so it is refused by name
	// (TestNULIsRefusedByName). A shell drops a NUL, so it cannot be what a
	// session means to run either.
	if strings.IndexByte(cmd, 0) >= 0 {
		return Finding{"nul", "a NUL byte", "a command with a NUL byte in it cannot be read the way the shell reads it, and its glob cannot be shown not to list the clone root"}
	}
	text := dropProseHeredocLines(shellcmd.StripQuotedHeredocs(cmd))
	if f := c.run(text); f.Found() {
		return f
	}
	// A quoted heredoc is data for cat, and the commands of a script for a
	// shell: read the body too when the COMMAND LINE names a shell (its prose
	// naming one is not a shell: TestReview226Verdicts, ghissue row).
	if text != cmd && c.namesShell(text) {
		return c.run(cmd)
	}
	return Finding{}
}

// dropProseHeredocLines removes the lines of an UNQUOTED heredoc body that
// cannot run anything: the shell expands only `$(` and a backtick there, so a
// line with neither is text for the program that reads it
// (TestReview226Verdicts). A line with either stays.
func dropProseHeredocLines(cmd string) string {
	cls := shellcmd.Classify(cmd)
	var out []string
	for pos := 0; pos <= len(cmd); {
		line, next := cmd[pos:], len(cmd)+1
		if end := strings.IndexByte(cmd[pos:], '\n'); end >= 0 {
			line, next = cmd[pos:pos+end], pos+end+1
		}
		prose := pos < len(cmd) && cls[pos] == shellcmd.ClassHeredocExpanded &&
			!strings.Contains(line, "$(") && !strings.Contains(line, "`")
		if !prose {
			out = append(out, line)
		}
		pos = next
	}
	return strings.Join(out, "\n")
}

// checker is the state of one command line.
type checker struct {
	home, root string
	rsegs      []string
	cwd        string // "" when unknown
	old        string // OLDPWD, the directory `cd -` returns to; "" when unknown
	full       bool   // a variable holding a path could not be remembered (maxVars)
	vars       map[string]string
	depth      int
	bud        *cmdBudget // shared by the nested command lines of one command
}

// The bounds of the brace expansion of a WHOLE command: maxWords and
// maxBraceWork bound one word, so a command of many small words must be bound
// too (TestManyBraceWordsAreBoundedInAllocations).
const (
	maxCmdLeaves = 4096
	maxCmdWork   = 1 << 22
)

// cmdBudget is what the expansions of one command have used.
type cmdBudget struct{ leaves, work int }

func (b *cmdBudget) spent() bool { return b.leaves > maxCmdLeaves || b.work > maxCmdWork }

func (c *checker) run(cmd string) Finding {
	var saved []string // the working directory outside each open subshell
	segs := tokenize(cmd)
	afterClose := false // the previous segment closed a `(` or a substitution
	names := -1         // does the line name a shell? (-1: not asked yet)
	for _, ws := range segs {
		closed := afterClose
		afterClose = false
		if len(ws) == 1 && ws[0].v == subshellOpen {
			saved = append(saved, c.cwd)
			continue
		}
		if len(ws) == 1 && ws[0].v == subshellClose {
			// A `)` that closes no subshell ends a case arm's pattern.
			if n := len(saved); n > 0 {
				c.cwd, saved = saved[n-1], saved[:n-1]
			}
			afterClose = true
			continue
		}
		if len(ws) == 1 && ws[0].v == cmdsubClose {
			afterClose = true
			continue
		}
		if len(ws) == 1 && strings.HasPrefix(ws[0].v, hereStringMark) {
			// `bash <<< 'cd <root>; ls go-*'`: the string is the shell's script, but
			// only when the line names a shell (`cat <<< 'ls go-*'` runs nothing).
			if names < 0 {
				names = 0
				if c.namesShell(cmd) {
					names = 1
				}
			}
			if names == 1 {
				if f := c.nested(strings.TrimPrefix(ws[0].v, hereStringMark)); f.Found() {
					return f
				}
			}
			continue
		}
		if f := c.segment(ws, closed); f.Found() {
			return f
		}
	}
	return Finding{}
}

func (c *checker) namesShell(cmd string) bool {
	for _, ws := range tokenize(cmd) {
		for _, w := range ws {
			if shells[path.Base(w.v)] {
				return true
			}
		}
	}
	return false
}

// testBracket are the words that open and close the `test` builtin.
var testBracket = map[string]bool{"[": true, "[[": true, "]": true, "]]": true}

// segment checks one simple command.
func (c *checker) segment(ws []word, afterClose bool) Finding {
	vals := make([]string, len(ws))
	for i, w := range ws {
		vals[i] = w.v
	}
	i, envDir := c.commandStart(vals)
	if c.full {
		return Finding{"bound", clip(strings.Join(vals, " ")), "more than 64 variables holding a path were assigned on one command line: past that the guard cannot follow where they point, so it refuses rather than allows (a bound whose overflow allows is not a bound)"}
	}
	saved := c.cwd
	defer func() { c.cwd = saved }()
	if envDir != "" {
		c.cwd = "" // env -C D: the directory is D for this command only
		if abs, ok := c.resolveWord(envDir); ok {
			c.cwd = abs
		}
	}
	checked := ws
	if len(ws) == 1 && !afterClose {
		// A lone word is a command name or a case pattern, never a listing. Not
		// one that follows a `)`: `ls $(pwd) <root>/go-*` is an argument of ls.
		checked = nil
	} else if vals[0] == "case" {
		for j, v := range vals {
			if v == "in" { // what follows is the first pattern
				checked = ws[:j]
				break
			}
		}
	}
	inTest := false
	for j, w := range checked {
		if testBracket[w.v] {
			// `[ -d x ]`: the brackets of test, not a glob. Between `[[` and `]]`
			// a `*` is a pattern of the comparison and nothing is expanded: but
			// only a `[[` that STARTS the command is the keyword (`ls [[ <root>/go-*`
			// lists).
			if w.v == "[[" && j == i {
				inTest = true
			} else if w.v == "]]" {
				inTest = false
			}
			continue
		}
		if inTest {
			continue
		}
		if f := c.globbedWord(w); f.Found() {
			return f
		}
	}
	if i >= len(vals) {
		return Finding{}
	}
	args := vals[i+1:]
	name := path.Base(vals[i])
	switch {
	case name == "find" || name == "gfind":
		return c.searched("find", args)
	case name == "fd" || name == "fdfind":
		return c.searched("fd", args)
	case shells[name]:
		if s, ok := shellScript(args); ok {
			return c.nested(s)
		}
	case name == "eval":
		return c.nested(strings.Join(args, " "))
	case name == "cd" || name == "pushd":
		// The new directory outlives this segment.
		saved = c.cd(args, saved)
	case name == "popd":
		saved = ""
	}
	return Finding{}
}

// shellScript is the command string of `bash [options] -c [options] 'cmd'`:
// the first operand that is not an option, once an option cluster holds a `c`.
// `--` ends the options (`bash -c -- 'cmd'`), `-o`/`+o`/`-O`/`+O` take a value
// in the next word, `--rcfile` and `--init-file` too, and `+x` is an option as
// `-x` is (bash manual, Invoking Bash).
func shellScript(args []string) (string, bool) {
	hasC := false
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case a == "--":
			if hasC && j+1 < len(args) {
				return args[j+1], true
			}
			return "", false
		case a == "-o" || a == "+o" || a == "-O" || a == "+O" || a == "--rcfile" || a == "--init-file":
			j++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			if a[0] == '-' && strings.Contains(a, "c") {
				hasC = true
			}
			// A cluster ending in o/O takes its value from the next word.
			if last := a[len(a)-1]; last == 'o' || last == 'O' {
				j++
			}
		default:
			if hasC {
				return a, true
			}
			return "", false // a script file: its text is not on the line
		}
	}
	return "", false
}

// boundFinding is what a bound that was reached refuses with: a bound whose
// overflow ALLOWS is not a bound.
func boundFinding(what string) Finding {
	return Finding{"bound", what, "the command nests `bash -c` or `eval` more than 4 levels deep: past that the guard cannot read what runs, so it refuses rather than allows (a bound whose overflow allows is not a bound)"}
}

// nested reads the string of `bash -c` or `eval` as a command line again.
func (c *checker) nested(s string) Finding {
	if c.depth >= maxDepth {
		return boundFinding(clip(s))
	}
	n := *c
	n.depth++
	return n.run(s)
}

// cd is the working directory after `cd args` from cwd: "" when it cannot be
// told. A word the shell expands that this cannot (`$X`, `+1`) is joined as
// written, as one path component, so `cd $X/..` is where it started.
func (c *checker) cd(args []string, cwd string) string {
	target, has := "", false
	for _, a := range args {
		if a == "--" {
			continue
		}
		if a == "-" {
			// OLDPWD: the directory before the previous cd. One this line never
			// saw (the first cd of the line) is unknown, and an unknown directory
			// is allowed (the "does NOT hold" list).
			back := c.old
			c.old = cwd
			return back
		}
		if !strings.HasPrefix(a, "-") {
			target, has = a, true
			break
		}
	}
	c.old = cwd
	if !has {
		return c.home
	}
	saved := c.cwd
	c.cwd = cwd
	abs, _ := c.resolveWord(target) // a word it cannot place resolves to ""
	c.cwd = saved
	return abs
}

// clip shortens the word a refusal quotes, in every arm
// (TestRefusalQuotesAreClipped).
func clip(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

// queryString reports a relative word whose only glob character is `?` and
// that has an `=` after it: the query of a URL (`curl example.com?x=1`), not
// the spelling of a listing. `go-zpkg-?` has no `=` and is still read.
func (c *checker) queryString(v string) bool {
	if v == "" || strings.ContainsAny(v[:1], "/~$") || strings.ContainsAny(v, "*[") {
		return false
	}
	q := strings.IndexByte(v, '?')
	return q >= 0 && strings.IndexByte(v[q:], '=') > 0
}

// alternatives is the ONE place a word's brace expansion is made, for every
// operand path: a glob word, the operand of cd/pushd/env -C, the directory of
// find/fd. Each caller judges EVERY alternative; a word the shell expands to
// a path under the root must be read as that path, not as written
// (`find ~/Documents/VCS/GIT/localhos{t,t} -name 'go-*'`). The expansion is
// charged to the command's budget (c.bud) here and nowhere else, so a brace bomb
// is refused the same way wherever it stands. ok is false when the expansion was
// refused by a bound: the word cannot be placed, and is not assumed to be outside
// the root.
func (c *checker) alternatives(tok string) (words []string, ok bool) {
	switch {
	case !strings.Contains(tok, "{"):
		return []string{tok}, true
	case c.bud.spent():
		return nil, false // no expansion is started once the command's budget is gone
	}
	words, work, ok := expandBracesWork(tok)
	c.bud.work += work
	if ok && len(words) > 1 {
		c.bud.leaves += len(words)
	}
	if !ok {
		return nil, false
	}
	return words, true
}

// resolveWord places a word that may brace-expand to several paths: the first
// alternative related to the root, or else the first it can place.
func (c *checker) resolveWord(tok string) (string, bool) {
	words, _ := c.alternatives(tok) // refused: no words, so nothing is placed
	first, have := "", false
	for _, t := range words {
		abs, ok := c.resolveAny(t)
		if !ok {
			continue
		}
		if _, above := c.aboveRoot(abs); above {
			return abs, true
		}
		if _, below := c.firstBelowRoot(abs); below {
			return abs, true
		}
		if !have {
			first, have = abs, true
		}
	}
	return first, have
}

// globbedWord is shape (a).
func (c *checker) globbedWord(w word) Finding {
	tok, _ := w.pathLike() // prose gives "", which resolve cannot place
	words, ok := c.alternatives(tok)
	if !ok && c.elsewhere(tok) {
		return Finding{}
	}
	if !ok {
		// Refuse, never allow: a bound whose overflow allows is not a bound
		// (TestBraceBombIsRefusedAndCheap). The word is not opaque either: it is the
		// one input that could hide a glob under the root. Only a word that
		// provably cannot reach the root is let through (elsewhere).
		return Finding{"glob", clip(w.v), "a word whose brace expansion is too large to check (more than 256 alternatives or 64 KiB of work in one word, or more than 4096 alternatives or 4 MiB of work in the command) cannot be shown not to be a glob in the first path segment below the clone root"}
	}
	for _, t := range words {
		// Judged per ALTERNATIVE, after the expansion: prose (an alternative
		// with whitespace in it) and the query of a URL are exemptions of ONE
		// alternative, never of a word that has another one beside it.
		if strings.ContainsAny(t, " \t\n") || c.queryString(t) {
			continue
		}
		cands, deep := paramWords(t)
		if deep {
			return Finding{"bound", clip(w.v), "a word that nests `${NAME:-…}` more than 32 levels deep cannot be shown not to reach the clone root, so it is refused rather than allowed"}
		}
		for _, cand := range cands {
			abs, ok := c.resolve(cand)
			if !ok {
				continue
			}
			first, below := c.firstBelowRoot(abs)
			if below && strings.ContainsAny(first, globChars) {
				return Finding{"glob", clip(w.v), "a glob in the first path segment below the clone root lists thousands of clones other sessions are working in, and the listing is truncated"}
			}
		}
	}
	return Finding{}
}

// elsewhere reports whether a word whose brace expansion was too large to read
// provably cannot name anything in the first segment below the root: it has no
// `..`, no later `$`, backtick or `~`, its literal text before the first brace
// has a directory part, and that directory is neither the root, above it, nor
// a place whose first segment below the root is a glob. A word that cannot be
// placed at all is one the ordinary check skips too.
func (c *checker) elsewhere(tok string) bool {
	// No brace, or one first: the first alternative decides where the word starts.
	open := strings.IndexByte(tok, '{')
	if open <= 0 {
		return false
	}
	if strings.Contains(tok, "..") || strings.ContainsAny(tok[1:], "$`~") {
		return false
	}
	p := tok[:open]
	dir := "."
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		dir = p[:i]
		if dir == "" {
			dir = "/"
		}
	} else if strings.HasPrefix(p, "$") || strings.HasPrefix(p, "~") {
		return false
	}
	abs, ok := c.resolve(dir)
	if !ok {
		return true
	}
	segs := splitPath(abs)
	n := min(len(segs), len(c.rsegs))
	if !c.matchesRoot(segs[:n]) {
		return true
	}
	return len(segs) > len(c.rsegs) && !strings.ContainsAny(segs[len(c.rsegs)], "*?[")
}

// shells are the programs whose -c argument is a command line.
var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "ash": true}

// reserved are the shell words that may stand before a command.
var reserved = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "while": true, "until": true,
	"do": true, "!": true, "{": true, "}": true, "fi": true, "done": true,
	"export": true, "local": true, "declare": true, "readonly": true, "typeset": true,
}

// wrapper describes a program that runs the next command: its options that
// take a value in a separate word, and how many plain operands precede that
// command.
type wrapper struct {
	valued   map[string]bool
	operands int
}

var wrappers = map[string]wrapper{
	"exec": {}, "command": {}, "builtin": {}, "nohup": {}, "time": {}, "setsid": {},
	"caffeinate": {valued: map[string]bool{"-t": true, "-w": true}},
	"timeout":    {valued: map[string]bool{"-s": true, "-k": true}, operands: 1},
	"nice":       {valued: map[string]bool{"-n": true}},
	"ionice":     {valued: map[string]bool{"-c": true, "-n": true, "-p": true}},
	"sudo":       {valued: map[string]bool{"-u": true, "-g": true, "-C": true, "-h": true, "-p": true, "-r": true, "-t": true, "-U": true, "-D": true, "-R": true, "-T": true}},
	"env":        {valued: map[string]bool{"-u": true, "-C": true, "-S": true}},
	"xargs":      {valued: map[string]bool{"-n": true, "-I": true, "-L": true, "-P": true, "-s": true, "-d": true, "-E": true, "-a": true, "-R": true, "-S": true}},
	"stdbuf":     {valued: map[string]bool{"-i": true, "-o": true, "-e": true}},
	"brief":      {valued: map[string]bool{"-n": true}},
}

// commandStart is the index of the command word of a segment: past
// assignments (recorded), reserved words and wrappers with their options. It
// also returns the directory of an `env -C`.
func (c *checker) commandStart(vals []string) (int, string) {
	envDir := ""
	i := 0
	for i < len(vals) {
		v := vals[i]
		if name, val, ok := assignment(v); ok {
			c.assign(name, val)
			i++
			continue
		}
		if reserved[v] {
			i++
			continue
		}
		w, ok := wrappers[path.Base(v)]
		if !ok {
			break
		}
		isEnv := path.Base(v) == "env"
		j := i + 1
		operands := w.operands
		for j < len(vals) {
			a := vals[j]
			switch {
			case a == "--":
				j++
			case isEnv && (a == "-C" || a == "--chdir") && j+1 < len(vals):
				envDir = vals[j+1]
				j += 2
			case isEnv && strings.HasPrefix(a, "--chdir="):
				envDir = strings.TrimPrefix(a, "--chdir=")
				j++
			case strings.HasPrefix(a, "-") && a != "-":
				j++
				if w.valued[a] && j < len(vals) {
					j++
				}
			case isEnv && isAssign(a):
				j++
			case operands > 0:
				operands--
				j++
			default:
				goto next
			}
		}
	next:
		i = j
	}
	return i, envDir
}

func isAssign(s string) bool { _, _, ok := assignment(s); return ok }

// assignment splits NAME=value.
func assignment(s string) (name, val string, ok bool) {
	name, val, ok = strings.Cut(s, "=")
	if !ok || name == "" || !isName(name) {
		return "", "", false
	}
	return name, val, true
}

func isName(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || i > 0 && b >= '0' && b <= '9') {
			return false
		}
	}
	return s != ""
}

// nameLen is the length of the longest prefix of s that isName accepts, in ONE
// left-to-right scan (a prefix test per character re-scans the prefix, which
// is quadratic: TestLongNameIsLinear).
func nameLen(s string) int {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || i > 0 && b >= '0' && b <= '9') {
			return i
		}
	}
	return len(s)
}

// maxVars bounds the variables remembered for one command line.
const maxVars = 64

// assign remembers NAME=value when value is a path this can place.
//
// A binding that cannot be remembered because maxVars are held sets c.full,
// and the segment is refused (segment): dropping it let the 64th assignment
// hide the root from every later `$NAME/go-*`.
func (c *checker) assign(name, val string) {
	delete(c.vars, name)
	if val == "" || !strings.ContainsAny(val[:1], "/~$") {
		return
	}
	if abs, ok := c.resolveAny(val); ok {
		if len(c.vars) >= maxVars {
			c.full = true
			return
		}
		c.vars[name] = abs
	}
}

// substituting are the operators of `${NAME<op>word}` whose result may be the
// word (POSIX 2.6.2): `:-` `-` `:=` `=` `:+` `+`. `:?` and `?` expand to
// nothing (they exit), so they are not here.
var substituting = []string{":-", "-", ":=", "=", ":+", "+"}

// paramWords are the words a token may expand to for the purpose of finding
// the root: the token with the parameter alone, and, for `${NAME<op>word}rest`
// with a substituting operator, word+rest read the same way (the word may be
// another `${…}`). `${NOPE:-<root>}/go-*` lists the root as `<root>/go-*`
// does.
//
// deep is true when the words nest more than maxParamDepth levels: the list is
// then incomplete and the caller must refuse, not allow.
func paramWords(tok string) (words []string, deep bool) {
	return paramWordsAt(tok, 0)
}

// maxParamDepth bounds the `${A:-${B:-…}}` nesting read, so the work is
// maxParamDepth scans of the word, never one scan per level of an unbounded one.
const maxParamDepth = 32

func paramWordsAt(tok string, depth int) ([]string, bool) {
	if len(tok) < 4 || tok[0] != '$' || tok[1] != '{' {
		return []string{tok}, false
	}
	end := matchingBrace(tok[1:])
	if end < 0 {
		return []string{tok}, false
	}
	inner, rest := tok[2:1+end], tok[2+end:]
	n := nameLen(inner)
	if n == 0 {
		return []string{tok}, false
	}
	out := []string{tok}
	op := inner[n:]
	for _, p := range substituting {
		if strings.HasPrefix(op, p) {
			if depth >= maxParamDepth {
				return out, true
			}
			more, deep := paramWordsAt(op[len(p):]+rest, depth+1)
			return append(out, more...), deep
		}
	}
	return out, false
}

// matchingBrace is the index in s (which starts with `{`) of the `}` that
// closes it, or -1.
func matchingBrace(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// resolveAny is resolve for a word that may name two places
// (`${X:-<root>}`): the first one related to the root, or else the first it
// can place.
func (c *checker) resolveAny(tok string) (string, bool) {
	first, have := "", false
	cands, _ := paramWords(tok)
	for _, cand := range cands {
		abs, ok := c.resolve(cand)
		if !ok {
			continue
		}
		if _, above := c.aboveRoot(abs); above {
			return abs, true
		}
		if _, below := c.firstBelowRoot(abs); below {
			return abs, true
		}
		if !have {
			first, have = abs, true
		}
	}
	return first, have
}

// resolve makes tok an absolute, cleaned path. It reports false for a word it
// cannot place (a relative word with no known working directory, a variable
// it does not know with no directory to join it to).
func (c *checker) resolve(tok string) (string, bool) {
	abs, ok := c.resolveText(tok)
	return unfirmlink(abs), ok
}

// firmlinkData is where macOS mounts the data volume: /System/Volumes/Data/Users
// is /Users through a firmlink, so the one directory has two spellings.
const firmlinkData = "/System/Volumes/Data"

// unfirmlink gives the spelling the root is written in.
func unfirmlink(abs string) string {
	// The volume is case-insensitive, like the rest of the root's spelling.
	n := len(firmlinkData)
	if len(abs) >= n && strings.EqualFold(abs[:n], firmlinkData) && (len(abs) == n || abs[n] == '/') {
		if len(abs) == n {
			return "/"
		}
		return abs[n:]
	}
	return abs
}

func (c *checker) resolveText(tok string) (string, bool) {
	switch {
	case tok == "":
		return "", false
	case tok[0] == '~':
		rest := tok[1:]
		user, after, _ := strings.Cut(rest, "/")
		switch {
		case user == "":
			return path.Join(c.home, after), true
		case user == "+":
			if c.cwd == "" {
				return "", false
			}
			return path.Join(c.cwd, after), true
		case strings.HasPrefix(after, "..") && c.cwd != "":
			// `cd ~u/..` with an unknown ~u: as written, one component.
			return path.Join(c.cwd, tok), true
		}
		// ~user/…: another user's home has the same layout, so it is read as ours.
		return path.Join(c.home, after), true
	case tok[0] == '$':
		// A reference varRef cannot read has name "": no case below matches
		// it and no variable is called "", so it falls to joined.
		name, after, _ := varRef(tok)
		var base string
		switch {
		case name == "HOME":
			base = c.home
		case name == "PWD":
			if c.cwd == "" {
				return "", false
			}
			base = c.cwd
		default:
			b, known := c.vars[name]
			if !known {
				if exits(tok) {
					// `${NAME:?msg}` of an unset NAME aborts the command: nothing is listed.
					return "", false
				}
				return c.joined(tok)
			}
			base = b
		}
		return path.Join(base, after), true
	case tok[0] == '/':
		return path.Clean(tok), true
	case tok[0] == '-':
		return "", false
	}
	return c.joined(tok)
}

// exits reports whether tok starts with `${NAME:?…}` or `${NAME?…}`, which
// substitutes nothing (it ends the command when NAME is unset).
func exits(tok string) bool {
	if len(tok) < 4 || tok[:2] != "${" {
		return false
	}
	end := matchingBrace(tok[1:])
	if end < 0 {
		return false
	}
	inner := tok[2 : 1+end]
	op := inner[nameLen(inner):]
	return strings.HasPrefix(op, ":?") || strings.HasPrefix(op, "?")
}

// joined puts a relative (or unplaceable) word under the working directory.
func (c *checker) joined(tok string) (string, bool) {
	if c.cwd == "" {
		return "", false
	}
	return path.Join(c.cwd, tok), true
}

// varRef reads $NAME or ${NAME…} at the start of tok and returns the name and
// the path that follows it. It reports false when a character other than a
// slash follows.
func varRef(tok string) (name, after string, ok bool) {
	s := tok[1:]
	if strings.HasPrefix(s, "{") {
		// The matching brace: a default may hold another `${…}`.
		end, depth := -1, 0
	scan:
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					end = i
					break scan
				}
			}
		}
		if end < 0 {
			return "", "", false
		}
		inner, rest := s[1:end], s[end+1:]
		n := nameLen(inner)
		if n == 0 || (rest != "" && rest[0] != '/') {
			return "", "", false
		}
		// `${NAME}`, a substituting operator (paramWords reads its word) or
		// `${NAME:?…}`: the parameter itself stands for the path. Any other
		// operator (`#` `%` `/` `:2` `^` `@`) rewrites the value, so the result
		// is UNKNOWN, not NAME.
		op := inner[n:]
		if op != "" && !strings.HasPrefix(op, ":?") && !strings.HasPrefix(op, "?") {
			known := false
			for _, p := range substituting {
				known = known || strings.HasPrefix(op, p)
			}
			if !known {
				return "", "", false
			}
		}
		return inner[:n], rest, true
	}
	n := nameLen(s)
	if n == 0 || (n < len(s) && s[n] != '/') {
		return "", "", false
	}
	return s[:n], s[n:], true
}

// firstBelowRoot walks abs against the root segment by segment, a glob
// segment matching case-insensitively, and returns the segment right below
// the root.
func (c *checker) firstBelowRoot(abs string) (string, bool) {
	segs := splitPath(abs)
	if len(segs) <= len(c.rsegs) || !c.matchesRoot(segs[:len(c.rsegs)]) {
		return "", false
	}
	return segs[len(c.rsegs)], true
}

// aboveRoot reports whether abs is the root or an ancestor of it, and how many
// directories below abs the root lies.
func (c *checker) aboveRoot(abs string) (dist int, ok bool) {
	segs := splitPath(abs)
	if len(segs) > len(c.rsegs) || !c.matchesRoot(segs) {
		return 0, false
	}
	return len(c.rsegs) - len(segs), true
}

// matchesRoot compares segs with the leading segments of the root.
func (c *checker) matchesRoot(segs []string) bool {
	for i, s := range segs {
		r := c.rsegs[i]
		if strings.ContainsAny(s, "$`") {
			// A segment with a parameter in it (`${NOPE:-local}host`) can be
			// anything: it is UNKNOWN, a wildcard, never a literal that fails
			// to match. A backtick never reaches here — a command substitution
			// ENDS the segment (tokenize.go, the `` ` `` and `$(` arms), so the
			// path around it is never one word, and the rules see neither half
			// measured in TestACommandSubstitutionInAPathIsNotSeenYet, filed
			// as #231 — the fix belongs in tokenize, not here.
			continue
		}
		if strings.ContainsAny(s, extGlobChars) {
			continue // an extended-glob segment (`^x`, `!(x)`) can be anything
		}
		if strings.ContainsAny(s, "*?[") {
			// POSIX 2.13.1 negates a class with `!`; Go's path.Match with `^`.
			pat := strings.ReplaceAll(strings.ToLower(s), "[!", "[^")
			// A pattern path.Match cannot read is unknown too, not a mismatch.
			if m, err := path.Match(pat, strings.ToLower(r)); err == nil && !m {
				return false
			}
		} else if !strings.EqualFold(s, r) {
			return false
		}
	}
	return true
}

func splitPath(abs string) []string {
	abs = strings.Trim(abs, "/")
	if abs == "" {
		return nil
	}
	return strings.Split(abs, "/")
}

// searched is shape (b) for find and fd.
func (c *checker) searched(name string, args []string) Finding {
	var dirs []string
	var hit string
	depth := -1
	exact := false
	if name == "find" {
		dirs, hit, depth, exact = findOperands(args)
	} else {
		dirs, hit, depth = fdOperands(args)
	}
	if hit == "" {
		return Finding{}
	}
	if len(dirs) == 0 && c.cwd != "" {
		dirs = []string{c.cwd}
	}
	for _, d := range dirs {
		alts, ok := c.alternatives(d)
		if !ok {
			if c.elsewhere(d) {
				continue
			}
			return Finding{"search", clip(d), "a directory whose brace expansion is too large to check cannot be shown not to be the clone root or above it, so it is refused rather than allowed"}
		}
		for _, alt := range alts {
			cands, deep := paramWords(alt)
			for _, cand := range cands {
				if f := c.searchedAt(name, d, cand, hit, depth, exact); f.Found() {
					return f
				}
			}
			if deep {
				return Finding{"bound", clip(d), "a directory that nests `${NAME:-…}` more than 32 levels deep cannot be shown not to be the clone root, so it is refused rather than allowed"}
			}
		}
	}
	return Finding{}
}

// searchedAt is searched for one reading (cand) of the directory d.
func (c *checker) searchedAt(name, d, cand, hit string, depth int, exact bool) Finding {
	abs, ok := c.resolve(cand)
	if !ok {
		return Finding{}
	}
	dist, above := c.aboveRoot(abs)
	if !above {
		return Finding{}
	}
	// A depth that stops at the root never lists what is in it.
	if depth >= 0 && depth <= dist {
		return Finding{}
	}
	// An exact name reads the root's own entries one level further down.
	if exact && depth >= 0 && depth <= dist+1 {
		return Finding{}
	}
	return Finding{"search", clip(name + " " + d + " … " + hit), name + " starts at the clone root or above it and matches by pattern: it descends into every clone there, lists thousands of clones other sessions are working in and prints far more than the one wanted. Run it in the ONE clone (" + name + " <root>/<org>-<repo> …), or stop it above the root with " + name + "'s depth limit (find -maxdepth N, fd --max-depth N, N no deeper than the root itself)"}
}

// findFlags are the options that may precede find's directories (POSIX -H -L
// -P, GNU -O, BSD -E -X -d -s -x).
func findFlag(a string) bool {
	switch a {
	case "-H", "-L", "-P", "-E", "-X", "-d", "-s", "-x":
		return true
	}
	return strings.HasPrefix(a, "-O")
}

// findOperands returns find's directory operands, the first pattern operand
// that makes it a search ("" when none) and its -maxdepth (-1 when none, or
// when any is not a number; the largest otherwise, the refusing side).
func findOperands(args []string) (dirs []string, hit string, depth int, exact bool) {
	depth = -1
	bad := false
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case findFlag(a):
			i++
		case (a == "-f" || a == "-D") && i+1 < len(args):
			if a == "-f" {
				dirs = append(dirs, args[i+1])
			}
			i += 2
		default:
			goto operands
		}
	}
operands:
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			continue
		}
		if strings.HasPrefix(a, "-") || a == "(" || a == "!" {
			break
		}
		dirs = append(dirs, a)
	}
	for ; i < len(args); i++ {
		switch args[i] {
		case "-exec", "-execdir", "-ok", "-okdir":
			// Its words are another command's: -maxdepth there is not find's.
			// `+` ends it only right after `{}` (POSIX find).
			for i+1 < len(args) && args[i+1] != ";" && !(args[i+1] == "+" && args[i] == "{}") {
				i++
			}
			i++
		case "-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-lname", "-ilname":
			// Any name: an exact one still descends into every clone.
			if i+1 < len(args) {
				glob := strings.ContainsAny(args[i+1], "*?[")
				if hit == "" || (exact && glob) {
					hit = args[i] + " " + args[i+1]
					exact = !glob
				}
			}
		case "-maxdepth":
			if i+1 < len(args) {
				n := atoi(args[i+1])
				bad = bad || n < 0
				depth = max(depth, n)
			}
		case "-regex", "-iregex":
			// A regex is a pattern whatever came before: an exact -name must
			// not hide it (TestReview226Verdicts).
			if i+1 < len(args) && (hit == "" || exact) {
				hit = args[i] + " " + args[i+1]
				exact = false
			}
		}
	}
	if bad {
		depth = -1
	}
	// An exact name still descends into every clone unless the depth limit
	// stops it: searched decides, because only it knows how far below the
	// starting directory the root lies (TestReview226Verdicts, -maxdepth rows).
	return dirs, hit, depth, exact
}

// atoi reads a decimal depth; anything else is -1, and a negative depth is
// no limit either (the caller only honours depth >= 0).
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// fdValued are fd's options that take a value in a separate word.
var fdValued = map[string]bool{
	"-t": true, "--type": true, "-e": true, "--extension": true,
	"-E": true, "--exclude": true, "-S": true, "--size": true, "-c": true, "--color": true,
	"-j": true, "--threads": true, "-o": true, "--owner": true, "--min-depth": true,
	"--changed-within": true, "--changed-before": true,
	"--path-separator": true, "--ignore-file": true, "--and": true, "--max-results": true,
	"--format": true,
}

// fdOperands returns fd's search paths and its pattern when it has one.
func fdOperands(args []string) (dirs []string, hit string, depth int) {
	var pos []string
	base := ""
	bad := false
	depth = -1
	setDepth := func(s string) {
		n := atoi(s)
		bad = bad || n < 0
		depth = max(depth, n)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		opt, val, eq := strings.Cut(a, "=")
		switch {
		case (a == "-d" || a == "--max-depth" || a == "--exact-depth") && i+1 < len(args):
			setDepth(args[i+1])
			i++
		case eq && (opt == "--max-depth" || opt == "--exact-depth"):
			setDepth(val)
		case len(a) > 2 && a[:2] == "-d" && atoi(a[2:]) >= 0:
			setDepth(a[2:])
		case a == "-h" || a == "--help" || a == "-V" || a == "--version":
			return nil, "", -1
		case a == "--base-directory" && i+1 < len(args):
			base = args[i+1]
			i++
		case eq && opt == "--base-directory":
			base = val
		case a == "--search-path" && i+1 < len(args):
			dirs = append(dirs, args[i+1])
			i++
		case eq && opt == "--search-path":
			dirs = append(dirs, val)
		case a == "-x" || a == "--exec":
			// Up to the terminating ; the words are the command to run.
			for i+1 < len(args) && args[i+1] != ";" {
				i++
			}
			i++
		case a == "-X" || a == "--exec-batch":
			i = len(args)
		case a == "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "-"):
			if !eq && fdValued[a] {
				i++
			}
		default:
			pos = append(pos, a)
		}
	}
	if bad {
		depth = -1
	}
	// No pattern at all matches everything: the widest listing of its paths.
	pat := "(no pattern)"
	if len(pos) > 0 {
		pat = pos[0]
		pos = pos[1:]
	}
	if pat == "" {
		pat = "(empty pattern)"
	}
	for _, d := range pos {
		if base != "" && !strings.ContainsAny(d[:min(1, len(d))], "/~$") {
			d = base + "/" + d
		}
		dirs = append(dirs, d)
	}
	if len(dirs) == 0 && base != "" {
		dirs = []string{base}
	}
	return dirs, pat, depth
}

// Advice is what to do instead, printed with a refusal.
const Advice = `The clone root holds thousands of clones that other sessions are working in; a
listing of it is truncated (so a wrong answer, not only a costly one) and invites
writing into someone else's working copy. The path of a clone is NAMED, not
searched: it is <org>-<repo>[-<topic>].

  1. Test the EXACT path:
         git -C ~/Documents/VCS/GIT/localhost/<org>-<repo> rev-parse HEAD
         cat ~/Documents/VCS/GIT/localhost/<org>-<repo>/.git/HEAD
  2. If the path is genuinely unknown, re-clone at a path you name, which is
     cheaper than finding it:
         cd ~/Documents/VCS/GIT/localhost && git clone https://github.com/<org>/<repo> <org>-<repo>-<topic>

A glob INSIDE one clone, and find <one clone> -name ..., are fine.`
