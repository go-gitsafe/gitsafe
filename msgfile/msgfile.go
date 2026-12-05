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
//	ghissue | ghpr            ... --body-file <file>    --body-file=<file>
//	ghrel   | ghrelease       ... --notes-file <file>   --notes-file=<file>
//
// (also with one dash, as the fleet shims accept; and the abbreviations of
// --file that git accepts: `--fil` for commit, `--fi` for tag), behind env,
// command, time, nice, nohup, exec, sudo, timeout, `brief --`, and the shell
// keywords `if then do else { !`, when the file, after symlinks, is a direct child
// of a directory named `scratchpad` under a `claude-*` directory. The path is
// resolved against the directory the command runs in, moved by `cd`, `pushd`
// and `git -C` (a subshell `( ... )` gives the directory back); a leading `~`,
// `$HOME` or `${HOME}` is expanded. A path over MaxPath bytes is refused: it is
// not resolved, and a hook that times out lets the command through.
//
// # What it does NOT refuse
//
// A subdirectory of the scratchpad root (`scratchpad/<agent>/msg`), a clone's
// `.git/`, anything under ~/Documents/VCS/GIT/localhost/ (even below a directory
// named `claude-*`), and `-` (stdin). Not covered: `git merge -F`,
// `git notes add -F`, `git commit-tree -F`, and a file read by redirection.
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
	"strconv"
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
	var stack []string // the directory to return to at each `)`
	for _, st := range statements(cmd) {
		switch {
		case st.open:
			stack = append(stack, dir)
			continue
		case st.close:
			if n := len(stack); n > 0 {
				dir, stack = stack[n-1], stack[:n-1]
			}
			continue
		}
		w := lead(st.words)
		if len(w) == 0 {
			continue
		}
		name := filepath.Base(w[0])
		if name == "cd" || name == "pushd" {
			switch args := skipDashes(w[1:]); {
			case len(args) == 0:
				if name == "cd" {
					dir = home
				}
			case args[0] == "-":
				// the previous directory: not known from the text.
			default:
				if p, ok := expand(args[0], home); ok {
					dir = absolute(dir, p)
				}
			}
			continue
		}
		for _, t := range targets(name, w[1:], &dir, home) {
			p, ok := expand(t.path, home)
			if !ok {
				continue
			}
			abs := absolute(t.dir, p)
			if len(abs) > MaxPath {
				// ⛔ FAIL CLOSED: resolving a path costs more than linearly in its
				// length, and a hook that times out lets the command through.
				return Finding{"msgfile", clip(t.match), "a message file whose path is over " + strconv.Itoa(MaxPath) + " bytes is not resolved here; use a shorter path", clip(abs)}
			}
			dest := resolve(abs)
			if InScratchRoot(dest) && !durable(dest, home) {
				return Finding{"msgfile", t.match, "a message file directly in the scratchpad root is shared with every parallel agent of the session, and another one may have written it", dest}
			}
		}
	}
	return Finding{}
}

// MaxPath is the longest path Check resolves; a longer one is refused.
const MaxPath = 4096

// clip shortens text echoed in a refusal.
func clip(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

// durable reports whether p is under ~/Documents/VCS/GIT/localhost/, which is
// allowed whatever the directories above it are called.
func durable(p, home string) bool {
	if home == "" {
		return false
	}
	root := home + "/Documents/VCS/GIT/localhost/"
	if strings.HasPrefix(p, root) {
		return true
	}
	r, err := filepath.EvalSymlinks(root)
	return err == nil && strings.HasPrefix(p, r+"/")
}

// skipDashes drops leading options (`--`, `-P`, `-L`) of cd and pushd.
func skipDashes(a []string) []string {
	for len(a) > 0 && len(a[0]) > 1 && a[0][0] == '-' {
		a = a[1:]
	}
	return a
}

// keywords start a command in the shell grammar; the command is the word after.
var keywords = map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true, "{": true, "!": true}

// lead removes what stands in front of the real command: assignments, shell
// keywords, and wrappers (env, command, time, nice, nohup, exec, builtin, sudo,
// timeout, and `brief ... --`) with their options.
func lead(w []string) []string {
	for len(w) > 0 {
		switch {
		case isAssign(w[0]) || keywords[w[0]]:
			w = w[1:]
		default:
			rest, ok := unwrap(filepath.Base(w[0]), w[1:])
			if !ok {
				return w
			}
			w = rest
		}
	}
	return w
}

// unwrap skips a wrapper's own options and operands; ok is false when name is
// not a wrapper.
func unwrap(name string, a []string) (rest []string, ok bool) {
	valued := ""
	switch name {
	case "env":
		valued = "uCS"
	case "command", "builtin", "exec", "nohup", "time":
	case "nice":
		valued = "n"
	case "sudo":
		valued = "ughpCDRTUrt"
	case "timeout":
		valued = "sk"
	case "brief":
		for i, x := range a {
			if x == "--" {
				return a[i+1:], true
			}
		}
		return nil, true
	default:
		return nil, false
	}
	i := 0
	for i < len(a) {
		x := a[i]
		switch {
		case x == "--":
			i++
			goto done
		case strings.HasPrefix(x, "--"):
			if (x == "--unset" || x == "--chdir") && name == "env" {
				i++
			}
			i++
		case len(x) > 1 && x[0] == '-':
			i++
			if len(x) == 2 && strings.IndexByte(valued, x[1]) >= 0 {
				i++
			}
		case name == "env" && isAssign(x):
			i++
		default:
			goto done
		}
	}
done:
	if i > len(a) {
		i = len(a)
	}
	if name == "timeout" && i < len(a) {
		i++ // the duration
	}
	return a[i:], true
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
			case a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" ||
				a == "--config-env" || a == "--super-prefix" || a == "--attr-source":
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
			case strings.HasPrefix(a, "--"):
				name, val, has := strings.Cut(a[2:], "=")
				switch {
				case fileOpt(name, sub):
					if has {
						out = append(out, target{val, d, "git " + sub + " " + a})
					} else if i+1 < len(args) {
						out = append(out, target{args[i+1], d, "git " + sub + " " + a + " " + args[i+1]})
						i++
					}
				case !has && longValued[name]:
					i++ // its value is a word, not an option.
				}
			case strings.HasPrefix(a, "-") && len(a) > 1:
				v, sep, isF, skip := shortCluster(sub, a)
				switch {
				case isF && !sep:
					out = append(out, target{v, d, "git " + sub + " " + a})
				case isF && i+1 < len(args):
					out = append(out, target{args[i+1], d, "git " + sub + " " + a + " " + args[i+1]})
					i++
				case skip:
					i++
				}
			}
		}
	case "ghissue", "ghpr", "ghrel", "ghrelease":
		// ⛔ Each tool's own flag: ghrel and ghrelease take --notes-file and have
		// no --body-file (their --help). The fleet shims also accept one dash.
		flag := "body-file"
		if name == "ghrel" || name == "ghrelease" {
			flag = "notes-file"
		}
		for i := 0; i < len(args); i++ {
			a := args[i]
			n := strings.TrimLeft(a, "-")
			if n == a || len(a)-len(n) > 2 {
				continue
			}
			f, val, has := strings.Cut(n, "=")
			if f != flag {
				continue
			}
			if has {
				out = append(out, target{val, *dir, name + " " + a})
			} else if i+1 < len(args) {
				out = append(out, target{args[i+1], *dir, name + " " + a + " " + args[i+1]})
				i++
			}
		}
	}
	return out
}

// longValued are long options of git commit and git tag whose value is the next
// word when it is not attached with `=`.
var longValued = map[string]bool{
	"message": true, "reedit-message": true, "reuse-message": true, "fixup": true,
	"squash": true, "trailer": true, "template": true, "cleanup": true, "author": true,
	"date": true, "pathspec-from-file": true, "unified": true, "inter-hunk-context": true,
	"local-user": true, "contains": true, "no-contains": true, "merged": true,
	"no-merged": true, "points-at": true, "sort": true, "format": true,
}

// fileOpt reports whether the long option name (without `--` and `=value`) is
// --file or an abbreviation git accepts. git takes any unique prefix: for commit
// `--fi` is ambiguous with --fixup and `--fil` is not; for tag `--fi` is not
// ambiguous (checked with git itself).
func fileOpt(name, sub string) bool {
	n := 3
	if sub == "tag" {
		n = 2
	}
	return len(name) >= n && strings.HasPrefix("file", name)
}

// shortCluster reads a cluster of short options of git commit or git tag. isF
// says -F is in it: v is the attached value, or sep says the value is the next
// word. skip says the cluster ends in an option whose value is the next word,
// which is not an option. An option with an optional value (commit -S and -u,
// tag -n) takes only an attached one, so it never swallows the next word.
func shortCluster(sub, a string) (v string, sep, isF, skip bool) {
	v, sep, isF = shortF(sub, a)
	return v, sep, isF, !isF && valuedShort(sub, a)
}

// shortValued are the short options of git commit (and git tag) that take a
// value, and shortOptional those whose value, when given, is attached.
func shortValued(sub string) (valued, optional string) {
	if sub == "tag" {
		return "mu", "n"
	}
	return "mcCtU", "Su"
}

// shortF finds an F in a cluster of short options. It reports the value when
// attached (`-Fx`, `-aFx`), or sep when the value is the next word (`-F`,
// `-aF`). A valued option before it (`-mF...`) swallows the rest as its own
// value, and an optional-valued one (`-S`, `-u`) its attached rest, so F there
// is text, not an option.
func shortF(sub, a string) (value string, sep, ok bool) {
	valued, optional := shortValued(sub)
	for j := 1; j < len(a); j++ {
		c := a[j]
		if c == 'F' {
			if j+1 < len(a) {
				return a[j+1:], false, true
			}
			return "", true, true
		}
		if strings.IndexByte(valued+optional, c) >= 0 {
			return "", false, false
		}
	}
	return "", false, false
}

// valuedShort reports whether a cluster ends in a short option that takes its
// value from the next word, so that word is not read as an option.
func valuedShort(sub, a string) bool {
	valued, optional := shortValued(sub)
	for j := 1; j < len(a); j++ {
		if strings.IndexByte(valued, a[j]) >= 0 {
			return j == len(a)-1
		}
		if strings.IndexByte(optional, a[j]) >= 0 {
			return false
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

// stmt is one simple command, or the `(` or `)` of a subshell.
type stmt struct {
	words       []string
	open, close bool
}

// statements splits cmd into commands at ; & | newline outside quotes, and each
// command into words with the quotes removed. Heredoc bodies are not read.
func statements(cmd string) []stmt {
	var out []stmt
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
			out = append(out, stmt{words: words})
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
		case c == '\\' && i+1 < len(cmd) && cmd[i+1] == '\n':
			i++ // a line continuation joins the lines.
		case c == '\\' && i+1 < len(cmd):
			has = true
			i++
			cur.WriteByte(cmd[i])
		case c == ' ' || c == '\t':
			flush()
		case c == '(' || c == ')':
			end()
			out = append(out, stmt{open: c == '(', close: c == ')'})
		case c == ';' || c == '&' || c == '|' || c == '\n':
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
