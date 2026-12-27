// Package overwrite recognises a command that writes an old version of a file
// over work git does not have: `git show main:f.go > f.go` while f.go holds
// changes that are neither staged nor committed.
//
// That line is `git checkout main -- f.go` spelled with a redirection. Package
// discard refuses the checkout whatever the state of the file, because its text
// is enough. Here the text is not enough: the same redirection onto a clean file
// or a scratch copy loses nothing. So this rule asks git about the target, and
// only about a target that the output of `git show` or `git cat-file` reaches.
//
// It came from a loss: a proof that a test failed on main put main's version of
// a file in place with `git show`, over an hour of uncommitted work, in the same
// batch as the copy that was meant to save it.
//
// What it does not judge, so that nobody reads its silence as an answer:
//   - a program that writes its own output (`go run ./gen > table.go`): running
//     it again over its last output is the normal way to work;
//   - `cp` and `mv`, which are also how work is restored from a copy;
//   - `>>`, which keeps what is there;
//   - a file git does not track;
//   - a target spelled with a variable other than $HOME and $PWD, or relative to
//     a directory that `cd` took from one;
//   - a script run by another shell (`sh -c '…'`), and a text over [MaxCommand]
//     bytes or [MaxOpeners] groupings.
package overwrite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"

	"github.com/go-gitsafe/gitsafe/discard"
)

const (
	// MaxCommand is the longest command read, in bytes.
	MaxCommand = 64 << 10
	// MaxOpeners is the largest number of ( [ { read: the parser recurses on them.
	MaxOpeners = 512
	// MaxTime bounds what one command may spend asking git.
	MaxTime = 5 * time.Second
)

// Advice says what to do instead.
const Advice = "Commit the work first, in a command of its own, then run this again; or do it in\n" +
	"another worktree. A copy made on the same line is not yet a copy anyone has checked.\n" +
	"If the changes really are to be thrown away: " + discard.Escape + "=1 git show …"

// Finding is one refusal, or the zero value.
type Finding struct {
	Match string // the statement that writes
	Why   string
}

// Found reports whether there is something to refuse.
func (f Finding) Found() bool { return f.Why != "" }

// Check reports whether cmd, run in cwd, writes the output of `git show` or
// `git cat-file` over a tracked file with changes that are not staged. home is
// $HOME.
func Check(cmd, cwd, home string) Finding {
	if !mayInvolve(cmd) {
		return Finding{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), MaxTime)
	defer cancel()
	return check(cmd, cwd, home, func(path string) (bool, error) { return unsaved(ctx, path) })
}

// mayInvolve keeps the parser and git out of nearly every command.
func mayInvolve(cmd string) bool {
	return len(cmd) <= MaxCommand &&
		strings.Contains(cmd, "git") &&
		(strings.Contains(cmd, "show") || strings.Contains(cmd, "cat-file")) &&
		(strings.Contains(cmd, ">") || strings.Contains(cmd, "tee")) &&
		strings.Count(cmd, "(")+strings.Count(cmd, "[")+strings.Count(cmd, "{") <= MaxOpeners
}

func check(cmd, cwd, home string, unsaved func(string) (bool, error)) Finding {
	// zsh is the shell the hook's commands run in; bash reads what zsh cannot.
	for _, v := range []syntax.LangVariant{syntax.LangZsh, syntax.LangBash} {
		f, err := syntax.NewParser(syntax.Variant(v)).Parse(strings.NewReader(cmd), "")
		if err == nil {
			w := walker{src: cmd, dir: cwd, home: home, unsaved: unsaved}
			w.walk(f)
			return w.found
		}
	}
	return Finding{}
}

// walker follows a command in the order it runs.
type walker struct {
	src, home string
	dir       string // where the next statement runs; "" when it cannot be told
	fed       bool   // stdin carries the output of git show
	unsaved   func(string) (bool, error)
	found     Finding
}

// walk visits the statements under n.
func (w *walker) walk(n syntax.Node) {
	syntax.Walk(n, func(m syntax.Node) bool {
		switch x := m.(type) {
		case *syntax.Stmt:
			w.stmt(x)
			return false
		case *syntax.Subshell:
			w.apart(x.Stmts, w.fed)
			return false
		case *syntax.CmdSubst:
			w.apart(x.Stmts, false)
			return false
		case *syntax.ProcSubst:
			w.apart(x.Stmts, false)
			return false
		}
		return true
	})
}

// apart visits statements whose `cd` does not outlive them.
func (w *walker) apart(stmts []*syntax.Stmt, fed bool) {
	in := *w
	in.fed = fed
	for _, s := range stmts {
		in.stmt(s)
	}
	w.found = in.found
}

func (w *walker) stmt(s *syntax.Stmt) {
	if w.fed || w.showsRevision(s) {
		for _, r := range s.Redirs {
			if truncates(r) {
				w.judge(s, r.Word)
			}
		}
	}
	if b, ok := s.Cmd.(*syntax.BinaryCmd); ok && (b.Op == syntax.Pipe || b.Op == syntax.PipeAll) {
		w.apart([]*syntax.Stmt{b.X}, w.fed)
		w.apart([]*syntax.Stmt{b.Y}, w.fed || w.showsRevision(b.X))
		return
	}
	if s.Cmd == nil {
		return
	}
	w.walk(s.Cmd)
	c, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(c.Args) == 0 {
		return
	}
	switch name, _ := w.literal(c.Args[0]); name {
	case "cd":
		w.cd(c.Args[1:])
	case "tee":
		if w.fed {
			w.tee(s, c.Args[1:])
		}
	}
}

// cd follows a change of directory.
func (w *walker) cd(args []*syntax.Word) {
	to := w.home
	for _, a := range args {
		p, ok := w.literal(a)
		if ok && (p == "-P" || p == "-L" || p == "--") {
			continue
		}
		if !ok || p == "-" {
			p = ""
		}
		to = w.resolve(p)
		break
	}
	w.dir = to
}

// tee judges the files tee writes, unless it appends.
func (w *walker) tee(s *syntax.Stmt, args []*syntax.Word) {
	var files []*syntax.Word
	flags := true
	for _, a := range args {
		p, _ := w.literal(a)
		switch {
		case flags && p == "--":
			flags = false
		case flags && (p == "--append" || strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "--") && strings.Contains(p, "a")):
			return
		case flags && strings.HasPrefix(p, "-"):
		default:
			files = append(files, a)
		}
	}
	for _, f := range files {
		w.judge(s, f)
	}
}

// judge refuses s when the file it writes holds work git does not have.
func (w *walker) judge(s *syntax.Stmt, target *syntax.Word) {
	if w.found.Found() {
		return
	}
	name, _ := w.literal(target)
	path := w.resolve(name)
	if path == "" {
		return
	}
	lost, err := w.unsaved(path)
	switch {
	case err != nil:
		w.found = Finding{
			Match: w.text(s),
			Why:   fmt.Sprintf("this writes a version from git over %s, and whether that file holds uncommitted work could not be read (%v).", name, err),
		}
	case lost:
		w.found = Finding{
			Match: w.text(s),
			Why:   fmt.Sprintf("this writes a version from git over %s, which has changes that are neither staged nor committed: they would be gone, with no reflog to find them in.", name),
		}
	}
}

// resolve makes p absolute, or "" when p or the directory is not known.
func (w *walker) resolve(p string) string {
	switch {
	case p == "":
		return ""
	case filepath.IsAbs(p):
		return filepath.Clean(p)
	case w.dir == "":
		return ""
	}
	return filepath.Join(w.dir, p)
}

func (w *walker) text(n syntax.Node) string {
	return w.src[n.Pos().Offset():n.End().Offset()]
}

// truncates reports whether r empties the file it names before writing.
func truncates(r *syntax.Redirect) bool {
	switch r.Op {
	case syntax.RdrOut, syntax.RdrClob, syntax.RdrAll, syntax.RdrAllClob:
		return true
	case syntax.DplOut: // `>&file` writes a file, `>&2` and `>&-` do not
		return strings.Trim(r.Word.Lit(), "0123456789-") != ""
	}
	return false
}

// runners start the command their arguments spell.
var runners = map[string]bool{
	"command": true, "env": true, "exec": true, "nice": true, "nohup": true,
	"noglob": true, "timeout": true, "brief": true, "rtk": true,
}

// showsRevision reports whether a command under n is a git show or a git
// cat-file that does not carry the escape.
func (w *walker) showsRevision(n syntax.Node) bool {
	found := false
	syntax.Walk(n, func(m syntax.Node) bool {
		if c, ok := m.(*syntax.CallExpr); ok && !w.escaped(c) {
			found = found || w.isShow(c.Args)
		}
		return !found
	})
	return found
}

func (w *walker) isShow(args []*syntax.Word) bool {
	words := make([]string, len(args))
	for i, a := range args {
		words[i], _ = w.literal(a)
	}
	for i, word := range words {
		if filepath.Base(word) == "git" {
			sub := subcommand(words[i+1:])
			return sub == "show" || sub == "cat-file"
		}
		if i == 0 && !runners[filepath.Base(word)] {
			return false
		}
	}
	return false
}

// subcommand skips git's own options.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			i++ // its value
		case !strings.HasPrefix(a, "-"):
			return a
		}
	}
	return ""
}

func (w *walker) escaped(c *syntax.CallExpr) bool {
	for _, a := range c.Assigns {
		if a.Name != nil && a.Name.Value == discard.Escape && a.Value != nil {
			v, _ := w.literal(a.Value)
			return v != "" && v != "0"
		}
	}
	return false
}

// literal is the text of a word, and whether it can be told without running
// anything. A word that cannot be told is "".
func (w *walker) literal(word *syntax.Word) (string, bool) {
	var sb strings.Builder
	for i, p := range word.Parts {
		if l, ok := p.(*syntax.Lit); ok && i == 0 && (l.Value == "~" && len(word.Parts) == 1 || strings.HasPrefix(l.Value, "~/")) {
			if w.home == "" {
				return "", false
			}
			sb.WriteString(w.home + unescape(l.Value[1:], false))
			continue
		}
		if !w.part(&sb, p, false) {
			return "", false
		}
	}
	return sb.String(), true
}

func (w *walker) part(sb *strings.Builder, p syntax.WordPart, quoted bool) bool {
	switch x := p.(type) {
	case *syntax.Lit:
		sb.WriteString(unescape(x.Value, quoted))
		return true
	case *syntax.SglQuoted:
		sb.WriteString(x.Value)
		return !x.Dollar
	case *syntax.DblQuoted:
		for _, q := range x.Parts {
			if !w.part(sb, q, true) {
				return false
			}
		}
		return !x.Dollar
	case *syntax.ParamExp:
		switch w.text(x) {
		case "$HOME", "${HOME}":
			sb.WriteString(w.home)
			return w.home != ""
		case "$PWD", "${PWD}":
			sb.WriteString(w.dir)
			return w.dir != ""
		}
	}
	return false
}

// unescape removes the backslashes the shell removes; between double quotes it
// removes only those in front of $ ` " and \. The parser has already joined the
// lines a backslash continues.
func unescape(s string, quoted bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (!quoted || strings.IndexByte("$`\"\\", s[i+1]) >= 0) {
			i++
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// unsaved reports whether path is a file git tracks whose content differs from
// the index: what is staged can be read back, what is not is only in the file.
func unsaved(ctx context.Context, path string) (bool, error) {
	// a redirection writes through a symbolic link, so git is asked about the
	// file at its end.
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // nothing there to lose
	}
	if err != nil {
		return false, err
	}
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	c := exec.CommandContext(ctx, "git", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false",
		"-C", filepath.Dir(real), "status", "--porcelain=v1", "-z", "--ignore-submodules", "--", filepath.Base(real))
	c.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		said := strings.TrimSpace(stderr.String())
		if strings.Contains(said, "not a git repository") || strings.Contains(said, "must be run in a work tree") {
			return false, nil
		}
		return false, fmt.Errorf("git status: %w: %s", err, said)
	}
	// "XY name": Y compares the file with the index. A blank is no difference, and
	// ? and ! are files git does not track.
	out := stdout.String()
	return len(out) > 1 && !strings.ContainsRune(" ?!", rune(out[1])), nil
}
