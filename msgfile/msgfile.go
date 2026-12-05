// Package msgfile answers one question: does this command read a commit,
// tag, issue, pull request or release message from a file that sits directly in
// a Claude scratchpad root?
//
// ⛔ Parallel agents of one session share their parent's scratchpad root, and a
// file written there by one is readable by all. Two agents once collided on a
// file of that kind: one wrote a commit message to it, the other ran
// `git commit -F` on it, and the wrong text reached a public pull request. The
// written rule ("message files go under your own directory") was not enough,
// because the collision is silent: the file exists, the command succeeds.
//
// # What it refuses
//
//	git commit -F <file>   -Ffile   --file <file>   --file=<file>
//	git tag    -F <file>   (same spellings)
//	ghissue | ghpr | ghrel | ghrelease  ... --body-file <file>   --body-file=<file>
//
// when the file, after symlinks, is a direct child of a directory named
// `scratchpad` under a `claude-*` directory. The path is resolved against the
// directory the command runs in, moved by `cd` and by `git -C`; a leading `~`,
// `$HOME` or `${HOME}` is expanded.
//
// # What it does NOT refuse
//
// A subdirectory of the scratchpad root (`scratchpad/<agent>/msg`), a clone's
// `.git/`, anything under ~/Documents/VCS/GIT/localhost/, and `-` (stdin).
//
// Every doubt allows: a path with any other `$VAR`, a command substitution or a
// backtick cannot be read from the text and is let through, as is a command
// inside `bash -c '...'`. A file that does not exist yet is judged by its
// directory, resolved through symlinks.
//
// There is no escape: the correct form costs one path change.
package msgfile

import (
	"path/filepath"
	"strings"
)

// Finding is why a command was refused. The zero value means nothing was found.
type Finding struct {
	Rule  string
	Match string
	Why   string
	// Path is the resolved file.
	Path string
}

// Found reports whether anything was found.
func (f Finding) Found() bool { return f.Rule != "" }

// Check reports whether cmd, run in cwd, reads a message from a file directly in
// a scratchpad root. home is $HOME.
func Check(cmd, cwd, home string) Finding {
	dir := cwd
	for _, st := range statements(cmd) {
		i := 0
		for i < len(st) && isAssign(st[i]) {
			i++
		}
		st = st[i:]
		if len(st) == 0 {
			continue
		}
		name := filepath.Base(st[0])
		if name == "cd" {
			if len(st) == 1 {
				dir = home
			} else if p, ok := expand(st[1], home); ok {
				dir = absolute(dir, p)
			}
			continue
		}
		for _, t := range targets(name, st[1:], &dir, home) {
			p, ok := expand(t.path, home)
			if !ok {
				continue
			}
			dest := resolve(absolute(t.dir, p))
			if InScratchRoot(dest) {
				return Finding{"msgfile", t.match, "a message file directly in the scratchpad root is shared with every parallel agent of the session, and another one may have written it", dest}
			}
		}
	}
	return Finding{}
}

// InScratchRoot reports whether p is a file directly in a scratchpad root.
func InScratchRoot(p string) bool {
	d := filepath.Dir(p)
	if filepath.Base(d) != "scratchpad" {
		return false
	}
	for _, c := range strings.Split(d, string(filepath.Separator)) {
		if strings.HasPrefix(c, "claude-") {
			return true
		}
	}
	return false
}

// target is a message file a command reads, the directory a relative path is
// judged against, and the text that named it.
type target struct{ path, dir, match string }

// targets lists the message files one command reads. dir is the directory the
// shell is in; `git -C` moves it for this command only.
func targets(name string, args []string, dir *string, home string) []target {
	var out []target
	switch name {
	case "git":
		d := *dir
		sub := ""
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "-C" && i+1 < len(args):
				if p, ok := expand(args[i+1], home); ok {
					d = absolute(d, p)
				}
				i++
			case a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
				i++
			case !strings.HasPrefix(a, "-"):
				sub = a
				args = args[i+1:]
			}
			if sub != "" {
				break
			}
		}
		if sub != "commit" && sub != "tag" {
			return nil
		}
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			switch {
			case a == "--file" && i+1 < len(args):
				out = append(out, target{args[i+1], d, "git " + sub + " --file " + args[i+1]})
				i++
			case strings.HasPrefix(a, "--file="):
				out = append(out, target{a[len("--file="):], d, "git " + sub + " " + a})
			case strings.HasPrefix(a, "--"):
				// another long option; its value, if separate, is not a file.
			case strings.HasPrefix(a, "-") && len(a) > 1:
				if v, sep, ok := shortF(a); ok {
					if sep {
						if i+1 < len(args) {
							out = append(out, target{args[i+1], d, "git " + sub + " " + a + " " + args[i+1]})
							i++
						}
					} else {
						out = append(out, target{v, d, "git " + sub + " " + a})
					}
				} else if valuedShort(a) && i+1 < len(args) {
					i++
				}
			}
		}
	case "ghissue", "ghpr", "ghrel", "ghrelease":
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--body-file" && i+1 < len(args):
				out = append(out, target{args[i+1], *dir, name + " --body-file " + args[i+1]})
				i++
			case strings.HasPrefix(a, "--body-file="):
				out = append(out, target{a[len("--body-file="):], *dir, name + " " + a})
			}
		}
	}
	return out
}

// shortValued are the short options of git commit and git tag that take a value.
const shortValued = "mFCctSu"

// shortF finds an F in a cluster of short options. It reports the value when
// attached (`-Fx`, `-aFx`), or sep when the value is the next word (`-F`,
// `-aF`). A valued option before it (`-mF...`) swallows the rest as its own
// value, so F there is text, not an option.
func shortF(a string) (value string, sep, ok bool) {
	for j := 1; j < len(a); j++ {
		c := a[j]
		if c == 'F' {
			if j+1 < len(a) {
				return a[j+1:], false, true
			}
			return "", true, true
		}
		if strings.IndexByte(shortValued, c) >= 0 {
			return "", false, false
		}
	}
	return "", false, false
}

// valuedShort reports whether a cluster ends in a short option that takes its
// value from the next word, so that word is not read as an option.
func valuedShort(a string) bool {
	for j := 1; j < len(a); j++ {
		if strings.IndexByte(shortValued, a[j]) >= 0 {
			return j == len(a)-1
		}
	}
	return false
}

// expand spells out a leading ~, $HOME or ${HOME}. Any other variable, command
// substitution or backtick cannot be read from the text, so ok is false and the
// caller allows.
func expand(p, home string) (string, bool) {
	switch {
	case p == "~" || p == "$HOME" || p == "${HOME}":
		return home, home != ""
	case strings.HasPrefix(p, "~/"):
		return home + p[1:], home != ""
	case strings.HasPrefix(p, "$HOME/"):
		return home + p[5:], home != ""
	case strings.HasPrefix(p, "${HOME}/"):
		return home + p[7:], home != ""
	}
	return p, !strings.ContainsAny(p, "$`") && p != "" && p != "-"
}

// absolute makes p absolute against dir without cleaning it, so that a `..`
// after a symlink is resolved by the file system rather than by the text.
func absolute(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return dir + "/" + p
}

// resolve follows symlinks. A file that does not exist yet is judged by its
// directory; when even that cannot be read the text is cleaned and used.
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	d, b := filepath.Split(filepath.Clean(p))
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return filepath.Join(r, b)
	}
	return filepath.Clean(p)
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

// statements splits cmd into commands at ; & | newline outside quotes, and each
// command into words with the quotes removed. Heredoc bodies are not read.
func statements(cmd string) [][]string {
	var out [][]string
	var words []string
	var cur strings.Builder
	has := false
	flush := func() {
		if has {
			words = append(words, cur.String())
		}
		cur.Reset()
		has = false
	}
	end := func() {
		flush()
		if len(words) > 0 {
			out = append(out, words)
		}
		words = nil
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\'':
			has = true
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				cur.WriteString(cmd[i+1:])
				i = len(cmd)
			} else {
				cur.WriteString(cmd[i+1 : i+1+j])
				i += j + 1
			}
		case c == '"':
			has = true
			for i++; i < len(cmd) && cmd[i] != '"'; i++ {
				if cmd[i] == '\\' && i+1 < len(cmd) {
					i++
				}
				cur.WriteByte(cmd[i])
			}
		case c == '\\' && i+1 < len(cmd):
			has = true
			i++
			cur.WriteByte(cmd[i])
		case c == ' ' || c == '\t':
			flush()
		case c == ';' || c == '&' || c == '|' || c == '\n' || c == '(' || c == ')':
			end()
		default:
			has = true
			cur.WriteByte(c)
		}
	}
	end()
	return out
}

// Advice is what to do instead, printed with a refusal.
const Advice = `Parallel agents of one session share the scratchpad root, so a message file
written directly in it can be read, or overwritten, by another agent. Write it
where only you use it:

    <your clone>/.git/msg-<topic>.txt   (git rev-parse --git-dir), or
    a subdirectory of your own, or ~/Documents/VCS/GIT/localhost/

and pass that path to -F / --file / --body-file. A path through an unexpanded
$VAR or a command substitution cannot be read here and is not judged.`
