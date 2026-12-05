package msgfile

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// variants are the dialects a command is read as. ⛔ A command is parsed by a
// real parser, never scanned: four rounds of hand-written scanning each missed
// one more shape (a heredoc body inside `$( )`, a redirection word in front of
// the command, a shell fed by a heredoc). zsh is the shell the hooks run in and
// bash the one `bash -c` runs; every dialect that parses the text is walked, and
// a text that none of them parses is REFUSED, not guessed at.
var variants = []syntax.LangVariant{syntax.LangZsh, syntax.LangBash}

// Check reports whether cmd, run in cwd, reads a message from a file directly in
// a scratchpad root. home is $HOME.
func Check(cmd, cwd, home string) Finding {
	if !mayInvolve(cmd) {
		return Finding{} // cannot name a message file: the parser is not even built
	}
	b := &budget{deadline: time.Now().Add(MaxTime)}
	return check(cmd, cwd, home, b, 0)
}

// check is Check with its bounds; depth is how deep a nested command is.
func check(cmd, cwd, home string, b *budget, depth int) Finding {
	parsed := 0
	start := *b
	most := start
	for _, v := range variants {
		f, err := syntax.NewParser(syntax.Variant(v)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			continue
		}
		parsed++
		// each reading spends from the same start: they are one command.
		vb := start
		w := &walker{home: home, b: &vb, depth: depth, dir: cwd}
		if fd := w.run(f); fd.Found() {
			return fd
		}
		most.resolves = max(most.resolves, vb.resolves)
		most.bytes = max(most.bytes, vb.bytes)
	}
	b.resolves, b.bytes = most.resolves, most.bytes
	if parsed == 0 {
		return refuse(cmd, "the command is not shell this check can read, so it cannot tell whether it names a message file in the scratchpad root; rewrite it plainly", "")
	}
	return Finding{}
}

// walker follows the commands of one parsed script in the order they run.
type walker struct {
	home   string
	b      *budget
	depth  int // how deep the script itself is nested (eval, sh -c, $( ))
	nest   int // substitutions open at this point of the tree
	dir    string
	pushed []string // the directories pushd left, for popd
	stack  []scope
	found  Finding
}

// scope is what Walk's closing call must undo: a subshell, `$( )` or `<( )`
// gives the directory back, and a substitution is one level deeper.
type scope struct {
	dir   string
	reset bool
	sub   bool
}

// onStmt is called at each statement walked; a test counts them.
var onStmt = func() {}

func (w *walker) run(f *syntax.File) Finding {
	syntax.Walk(f, func(n syntax.Node) bool {
		if w.found.Found() {
			return false
		}
		if n == nil {
			s := w.stack[len(w.stack)-1]
			w.stack = w.stack[:len(w.stack)-1]
			if s.reset {
				w.dir = s.dir
			}
			if s.sub {
				w.nest--
			}
			return true
		}
		s := scope{}
		switch x := n.(type) {
		case *syntax.Stmt:
			onStmt()
			if !time.Now().Before(w.b.deadline) {
				w.found = refuse("", "the command took too long to read; split it", "")
				return false
			}
			if c, ok := x.Cmd.(*syntax.CallExpr); ok {
				w.call(c, x.Redirs)
			}
		case *syntax.Subshell:
			s = scope{dir: w.dir, reset: true}
		case *syntax.CmdSubst, *syntax.ProcSubst:
			if w.depth+w.nest >= MaxDepth {
				w.found = refuse("", "commands nested more than "+strconv.Itoa(MaxDepth)+" deep are not read here; flatten it", "")
				return false
			}
			w.nest++
			s = scope{dir: w.dir, reset: true, sub: true}
		}
		w.stack = append(w.stack, s)
		return true
	})
	return w.found
}

// isShell reports whether name is a shell that runs a script it is given with
// -c, on a here-document or on a here-string.
func isShell(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "dash", "ksh", "csh", "tcsh", "fish":
		return true
	}
	return false
}

// script checks the text of eval, `sh -c` or a shell's input, which runs in dir.
func (w *walker) script(text, dir string) {
	if w.depth+w.nest >= MaxDepth {
		w.found = refuse(text, "commands nested more than "+strconv.Itoa(MaxDepth)+" deep are not read here; flatten it", "")
		return
	}
	if f := check(text, dir, w.home, w.b, w.depth+w.nest+1); f.Found() {
		w.found = f
	}
}

// call checks one simple command.
func (w *walker) call(c *syntax.CallExpr, redirs []*syntax.Redirect) {
	words := make([]string, 0, len(c.Args))
	for _, a := range c.Args {
		words = append(words, w.word(a, false))
	}
	d := w.dir
	for len(words) > 0 {
		name := filepath.Base(words[0])
		if name == "env" {
			if text, rest, ok := envSplit(words[1:]); ok {
				// env -S 'words': the string is split into the command to run.
				w.script(strings.Join(append([]string{text}, rest...), " "), d)
				return
			}
			if p := envChdir(words[1:]); p != "" {
				if q, ok := expandIn(p, w.home, d); ok {
					d = absolute(d, q)
				}
			}
		}
		rest, ok := unwrap(name, words[1:])
		if !ok {
			break
		}
		words = rest
	}
	if len(words) == 0 {
		return
	}
	name := filepath.Base(words[0])
	args := words[1:]
	switch {
	case name == "eval":
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) > 0 {
			w.script(strings.Join(args, " "), d)
		}
		return
	case name == "trap":
		// trap [--] 'code' SIGNAL...: the first operand is code run later.
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) > 1 && args[0] != "-" && !strings.HasPrefix(args[0], "-") {
			w.script(args[0], d)
		}
		return
	case isShell(name):
		sh := parseShell(args)
		switch {
		case sh.inert:
			return
		case sh.c && !sh.located:
			w.found = refuse(name, "this shell is given -c but the command string could not be located among its options, so this check cannot read what it runs; put the string right after the options, or run a script file", "")
			return
		case sh.c:
			w.script(sh.text, d)
			return
		}
		seen := false
		for _, r := range redirs {
			switch {
			case r.Hdoc != nil && (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc):
				seen = true
				w.script(w.word(r.Hdoc, true), d)
			case r.Word != nil && r.Op == syntax.WordHdoc:
				seen = true
				w.script(w.word(r.Word, false), d)
			}
			if w.found.Found() {
				return
			}
		}
		if !seen && sh.stdin {
			w.found = refuse(name, "a shell reading its script from a pipe, a redirection or the terminal runs text this check cannot see, so it cannot tell whether it names a message file in the scratchpad root; pass the script with -c '...' or a heredoc, or run a script file", "")
		}
		return
	}
	switch name {
	case "popd":
		if n := len(w.pushed); n > 0 {
			w.dir, w.pushed = w.pushed[n-1], w.pushed[:n-1]
		}
		return
	case "cd", "pushd":
		switch a := skipDashes(args); {
		case len(a) == 0:
			if name == "cd" {
				w.dir = w.home
			}
		case a[0] == "-":
			// the previous directory: not known from the text.
		default:
			if p, ok := expandIn(a[0], w.home, d); ok {
				if name == "pushd" {
					w.pushed = append(w.pushed, w.dir)
				}
				w.dir = absolute(d, p)
			}
		}
		return
	}
	for _, t := range targets(name, args, &d, w.home) {
		p, ok := expandIn(t.path, w.home, t.dir)
		if !ok {
			continue
		}
		abs := absolute(t.dir, p)
		if len(abs) > MaxPath {
			w.found = refuse(t.match, "a message file whose path is over "+strconv.Itoa(MaxPath)+" bytes is not resolved here; use a shorter path", abs)
			return
		}
		w.b.resolves++
		w.b.bytes += len(abs)
		if w.b.resolves > MaxResolves || w.b.bytes > MaxBytes {
			w.found = refuse(t.match, "more than "+strconv.Itoa(MaxResolves)+" message files, or "+strconv.Itoa(MaxBytes)+" bytes of paths, in one command are not resolved here; split it", abs)
			return
		}
		dest, ok := resolveWithin(abs, w.b.deadline)
		if !ok {
			w.found = refuse(t.match, "the message file's path took too long to resolve; use a path without long chains of symbolic links", abs)
			return
		}
		if InScratchRoot(dest) && !durable(dest, w.home) {
			w.found = Finding{"msgfile", t.match, hitWhy, dest}
			return
		}
	}
}

// shellRun is what the options of a shell invocation say it will run.
type shellRun struct {
	inert   bool   // --version / --help: nothing runs
	c       bool   // a -c option is present (in any cluster)
	located bool   // with c: the command string was found
	text    string // the command string
	stdin   bool   // without c: the script comes from standard input
}

// parseShell reads the options of `sh [options] [operand...]`. A short cluster
// holding c, in any position or order, takes the first operand after the
// options as the command string; -o, +o, -O, +O, --rcfile and --init-file take
// a word; `--` ends the options. When c is present and no operand is left,
// located is false and the caller refuses.
func parseShell(a []string) shellRun {
	var r shellRun
	i := 0
	hasS := false
loop:
	for ; i < len(a); i++ {
		x := a[i]
		switch {
		case x == "--version" || x == "--help":
			return shellRun{inert: true}
		case x == "--":
			i++
			break loop
		case x == "-":
			hasS = true
			i++
			break loop
		case x == "--rcfile" || x == "--init-file":
			i++
		case strings.HasPrefix(x, "--"):
		case len(x) > 1 && (x[0] == '-' || x[0] == '+'):
			if x[0] == '-' && strings.Contains(x, "c") {
				r.c = true
			}
			if x[0] == '-' && strings.Contains(x, "s") {
				hasS = true
			}
			if strings.ContainsAny(x[1:], "oO") {
				i++ // -o, -O (and a cluster holding them) name an option
			}
		default:
			break loop
		}
	}
	operands := []string(nil)
	if i < len(a) {
		operands = a[i:]
	}
	switch {
	case r.c:
		if len(operands) > 0 {
			r.text, r.located = operands[0], true
		}
	case hasS || len(operands) == 0:
		r.stdin = true
	}
	return r
}

// envSplit reads `env -S string` (also -Sstring, --split-string string and
// --split-string=string) among env's options: text is the string to split into
// the command, rest the words after it.
func envSplit(a []string) (text string, rest []string, ok bool) {
	for i := 0; i < len(a); i++ {
		x := a[i]
		switch {
		case x == "--":
			return "", nil, false
		case x == "-S" || x == "--split-string":
			if i+1 < len(a) {
				return a[i+1], a[i+2:], true
			}
			return "", nil, true
		case strings.HasPrefix(x, "--split-string="):
			return x[len("--split-string="):], a[i+1:], true
		case strings.HasPrefix(x, "--"):
			if longSeparate("env", x[2:]) {
				i++
			}
		case len(x) > 2 && x[0] == '-' && x[1] == 'S':
			return x[2:], a[i+1:], true
		case len(x) == 2 && x[0] == '-' && strings.IndexByte("uCPa", x[1]) >= 0:
			i++
		case len(x) > 1 && x[0] == '-':
		case isAssign(x):
		default:
			return "", nil, false
		}
	}
	return "", nil, false
}

// envChdir returns the directory env is told to change to (`-C d`, `-Cd`,
// `--chdir d`, `--chdir=d`), or "".
func envChdir(a []string) (dir string) {
	for i := 0; i < len(a); i++ {
		x := a[i]
		switch {
		case x == "--":
			return dir
		case strings.HasPrefix(x, "--chdir="):
			dir = x[len("--chdir="):]
		case x == "--chdir" || x == "-C":
			if i+1 < len(a) {
				dir = a[i+1]
			}
			i++
		case strings.HasPrefix(x, "--"):
			if longSeparate("env", x[2:]) {
				i++
			}
		case len(x) > 2 && x[0] == '-' && x[1] == 'C':
			dir = x[2:]
		case len(x) == 2 && x[0] == '-' && strings.IndexByte("uSPa", x[1]) >= 0:
			i++
		case len(x) > 1 && x[0] == '-':
		case isAssign(x):
		default:
			return dir
		}
	}
	return dir
}

// isAssign reports whether w is a NAME=value prefix.
func isAssign(w string) bool {
	n, _, ok := strings.Cut(w, "=")
	if !ok || n == "" {
		return false
	}
	for _, c := range n {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// unknown stands for anything the text does not give: a path holding it is not
// resolved and is let through.
const unknown = "$_"

// word spells a word as the shell would pass it, with quotes and escapes
// removed. $HOME and ${HOME} stay as written (expand reads them), $PWD is the
// directory the shell is in, and any other expansion is unknown. raw is for a
// here-document body, whose backslashes are text.
func (w *walker) word(wd *syntax.Word, raw bool) string {
	var sb strings.Builder
	w.parts(&sb, wd.Parts, false, raw)
	return sb.String()
}

func (w *walker) parts(sb *strings.Builder, ps []syntax.WordPart, dq, raw bool) {
	for _, p := range ps {
		switch x := p.(type) {
		case *syntax.Lit:
			sb.WriteString(unescape(x.Value, dq, raw))
		case *syntax.SglQuoted:
			if x.Dollar {
				sb.WriteString(ansiC(x.Value))
			} else {
				sb.WriteString(x.Value)
			}
		case *syntax.DblQuoted:
			w.parts(sb, x.Parts, true, raw)
		case *syntax.ParamExp:
			var buf bytes.Buffer
			_ = syntax.NewPrinter().Print(&buf, x)
			switch s := buf.String(); s {
			case "$HOME", "${HOME}":
				sb.WriteString(s)
			case "$PWD", "${PWD}":
				if w.dir == "" {
					sb.WriteString(unknown)
				} else {
					sb.WriteString(w.dir)
				}
			default:
				sb.WriteString(unknown)
			}
		default:
			sb.WriteString(unknown)
		}
	}
}

// unescape removes the backslashes of an unquoted (or double-quoted) literal.
func unescape(s string, dq, raw bool) string {
	if raw || !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			c := s[i+1]
			if c == '\n' {
				i++
				continue
			}
			if !dq || strings.IndexByte("$`\"\\", c) >= 0 {
				i++
				sb.WriteByte(c)
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// ansiC decodes the escapes of $'...'.
func ansiC(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, `\'`):
			sb.WriteByte('\'')
			s = s[2:]
		case strings.HasPrefix(s, `\e`), strings.HasPrefix(s, `\E`):
			sb.WriteByte(0x1b)
			s = s[2:]
		case s[0] == '\\' && len(s) > 1:
			if c, multi, tail, err := strconv.UnquoteChar(s, 0); err == nil {
				if multi {
					sb.WriteRune(c)
				} else {
					sb.WriteByte(byte(c))
				}
				s = tail
			} else {
				sb.WriteByte(s[1])
				s = s[2:]
			}
		default:
			sb.WriteByte(s[0])
			s = s[1:]
		}
	}
	return sb.String()
}
