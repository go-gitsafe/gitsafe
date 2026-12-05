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
// # What it reads
//
// Command substitutions `$(...)` and backticks (also inside double quotes and in
// an unquoted heredoc body), `eval ...`, and `sh|bash|zsh|dash|ksh -c '...'` are
// read as commands of their own. A `#` comment and a heredoc body (quoted or not)
// are skipped, so an apostrophe there opens no string; a quoted heredoc body is
// data, an unquoted one is read only for its substitutions. Redirections
// (`2>&1`, `&>f`, `>|f`, `>f cmd`) are not separators. `popd` and `~+` are
// followed; the wrappers noglob, nocorrect, stdbuf and xargs are skipped, with
// the separate-value options of env, timeout (`--signal`), exec (`-a`).
//
// # Bounds
//
// Work is bounded and fails CLOSED: more than MaxResolves resolved paths,
// MaxBytes of paths, nesting deeper than MaxDepth, or MaxTime spent are all
// refused with a reason, because a hook that times out lets the command through.
//
// A path with any other `$VAR` cannot be read from the text and is let through.
// A file that does not exist yet is judged by its directory, resolved through
// symlinks.
//
// There is no escape: the correct form costs one path change.
package msgfile

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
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
	b := &budget{deadline: time.Now().Add(MaxTime)}
	return check(cmd, cwd, home, b, 0)
}

// The bounds of one Check. ⛔ Resolving a path through symlinks costs far more
// than its length (a chain of links, each a long path, took seconds for a
// command of 70 bytes), and a hook that times out lets the command through. So
// the work is bounded and every bound FAILS CLOSED: a command above one is
// refused, never let through.
const (
	// MaxPath is the longest path Check resolves.
	MaxPath = 4096
	// MaxResolves is how many message files one command may name.
	MaxResolves = 8
	// MaxBytes is the total length of the paths resolved for one command.
	MaxBytes = 16 << 10
	// MaxDepth is how deep command substitutions, eval and `sh -c` may nest.
	MaxDepth = 8
	// MaxTime is the wall clock one Check may spend; the hook's own is 10 s.
	MaxTime = 2 * time.Second
)

// budget is what is left of the bounds.
type budget struct {
	resolves, bytes int
	deadline        time.Time
}

// resolveFn resolves a path; a test replaces it with one that never returns.
var resolveFn = resolve

// resolveWithin resolves p within what is left of the time; ok is false when it
// is not done by then (the goroutine is left to finish, the hook exits anyway).
func resolveWithin(p string, deadline time.Time) (string, bool) {
	left := time.Until(deadline)
	if left <= 0 {
		return "", false
	}
	done := make(chan string, 1)
	go func() { done <- resolveFn(p) }()
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case r := <-done:
		return r, true
	case <-t.C:
		return "", false
	}
}

func refuse(match, why, path string) Finding {
	return Finding{"msgfile", clip(match), why, clip(path)}
}

// check is Check with its bounds; depth is how deep a nested command is.
func check(cmd, cwd, home string, b *budget, depth int) Finding {
	dir := cwd
	var stack []string  // the directory to return to at each `)`
	var pushed []string // the directories pushd left, for popd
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
		case st.sub != "":
			if f := nested(st.sub, dir, home, b, depth); f.Found() {
				return f
			}
			continue
		}
		w := lead(st.words)
		if len(w) == 0 {
			continue
		}
		name := filepath.Base(w[0])
		if text, ok := inner(name, w[1:]); ok {
			if f := nested(text, dir, home, b, depth); f.Found() {
				return f
			}
			continue
		}
		switch name {
		case "popd":
			if n := len(pushed); n > 0 {
				dir, pushed = pushed[n-1], pushed[:n-1]
			}
			continue
		case "cd", "pushd":
			switch args := skipDashes(w[1:]); {
			case len(args) == 0:
				if name == "cd" {
					dir = home
				}
			case args[0] == "-":
				// the previous directory: not known from the text.
			default:
				if p, ok := expandIn(args[0], home, dir); ok {
					if name == "pushd" {
						pushed = append(pushed, dir)
					}
					dir = absolute(dir, p)
				}
			}
			continue
		}
		for _, t := range targets(name, w[1:], &dir, home) {
			p, ok := expandIn(t.path, home, t.dir)
			if !ok {
				continue
			}
			abs := absolute(t.dir, p)
			if len(abs) > MaxPath {
				return refuse(t.match, "a message file whose path is over "+strconv.Itoa(MaxPath)+" bytes is not resolved here; use a shorter path", abs)
			}
			b.resolves++
			b.bytes += len(abs)
			if b.resolves > MaxResolves || b.bytes > MaxBytes {
				return refuse(t.match, "more than "+strconv.Itoa(MaxResolves)+" message files, or "+strconv.Itoa(MaxBytes)+" bytes of paths, in one command are not resolved here; split it", abs)
			}
			dest, ok := resolveWithin(abs, b.deadline)
			if !ok {
				return refuse(t.match, "the message file's path took too long to resolve; use a path without long chains of symbolic links", abs)
			}
			if InScratchRoot(dest) && !durable(dest, home) {
				return Finding{"msgfile", t.match, "a message file directly in the scratchpad root is shared with every parallel agent of the session, and another one may have written it", dest}
			}
		}
	}
	return Finding{}
}

// nested checks the text of a command substitution, eval or `sh -c`, which runs
// in the directory the shell is in.
func nested(text, dir, home string, b *budget, depth int) Finding {
	if depth >= MaxDepth {
		return refuse(text, "commands nested more than "+strconv.Itoa(MaxDepth)+" deep are not read here; flatten it", "")
	}
	return check(text, dir, home, b, depth+1)
}

// inner returns the command text that eval, or a shell run with -c, executes.
func inner(name string, a []string) (string, bool) {
	switch name {
	case "eval":
		return strings.Join(a, " "), len(a) > 0
	case "bash", "sh", "zsh", "dash", "ksh":
		for i, x := range a {
			if len(x) > 1 && x[0] == '-' && x[1] != '-' && strings.HasSuffix(x, "c") && i+1 < len(a) {
				return a[i+1], true
			}
		}
	}
	return "", false
}

// expandIn is expand that also spells `~+`, the current directory, as zsh and
// bash do; `~-` is not known from the text and is not expanded.
func expandIn(p, home, pwd string) (string, bool) {
	switch {
	case p == "~+":
		return pwd, pwd != ""
	case strings.HasPrefix(p, "~+/"):
		return pwd + p[2:], pwd != ""
	}
	return expand(p, home)
}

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
		case isRedir(w[0]):
			// `>f cmd` and `> f cmd`: the redirection stands before the command.
			n := 1
			if strings.Trim(w[0], "0123456789<>&|") == "" {
				n = 2
			}
			w = w[min(n, len(w)):]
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
	case "command", "builtin", "nohup", "time", "noglob", "nocorrect":
	case "exec":
		valued = "a"
	case "stdbuf":
		valued = "ioe"
	case "xargs":
		valued = "IiLnPsdEa"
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
			if longSeparate(name, x[2:]) {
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

// longSeparate reports whether the long option opt of wrapper takes its value
// as the next word (given with `=` it is one word and this is not asked).
func longSeparate(wrapper, opt string) bool {
	if strings.Contains(opt, "=") {
		return false
	}
	switch wrapper {
	case "env":
		return opt == "unset" || opt == "chdir"
	case "timeout":
		return opt == "signal" || opt == "kill-after"
	case "stdbuf":
		return opt == "input" || opt == "output" || opt == "error"
	case "xargs":
		switch opt {
		case "arg-file", "delimiter", "eof", "max-args", "max-lines", "max-procs", "max-chars", "process-slot-var":
			return true
		}
	}
	return false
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
				if p, ok := expandIn(args[i+1], home, d); ok {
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

// isRedir reports whether w is a redirection: optional digits, then < > or &>.
func isRedir(w string) bool {
	w = strings.TrimLeft(w, "0123456789")
	return strings.HasPrefix(w, ">") || strings.HasPrefix(w, "<") || strings.HasPrefix(w, "&>")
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

// stmt is one simple command, the `(` or `)` of a subshell, or the text of a
// command substitution (`$(...)` or backticks) found where it stands.
type stmt struct {
	words       []string
	open, close bool
	sub         string
}

// substAt reads the command substitution that starts at cmd[i], `$(` or a
// backtick, and returns its text and the index of its last byte. One that is
// never closed runs to the end: it is read, not skipped, so a stray quote
// cannot hide what follows.
func substAt(cmd string, i int) (text string, last int) {
	if cmd[i] == '`' {
		for j := i + 1; j < len(cmd); j++ {
			switch cmd[j] {
			case '\\':
				j++
			case '`':
				return cmd[i+1 : j], j
			}
		}
		return cmd[i+1:], len(cmd) - 1
	}
	depth := 1
	for j := i + 2; j < len(cmd); j++ {
		switch cmd[j] {
		case '\\':
			j++
		case '\'':
			if k := strings.IndexByte(cmd[j+1:], '\''); k >= 0 {
				j += k + 1
			} else {
				j = len(cmd)
			}
		case '"':
			for j++; j < len(cmd) && cmd[j] != '"'; j++ {
				if cmd[j] == '\\' {
					j++
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return cmd[i+2 : j], j
			}
		}
	}
	return cmd[min(i+2, len(cmd)):], len(cmd) - 1
}

// isSubst reports whether a command substitution starts at cmd[i].
func isSubst(cmd string, i int) bool {
	return cmd[i] == '`' || cmd[i] == '$' && i+1 < len(cmd) && cmd[i+1] == '('
}

// heredoc is one `<<DELIM` waiting for its body, which starts on the next line.
type heredoc struct {
	delim         string
	dash, literal bool // <<-, and a quoted delimiter (no expansion in the body)
}

// readHeredoc reads the operator at cmd[i:] (which starts with `<<` and is not
// `<<<`); it returns the heredoc and the index of the last byte it used.
func readHeredoc(cmd string, i int) (heredoc, int, bool) {
	j := i + 2
	var h heredoc
	if j < len(cmd) && cmd[j] == '-' {
		h.dash = true
		j++
	}
	for j < len(cmd) && (cmd[j] == ' ' || cmd[j] == '\t') {
		j++
	}
	var d strings.Builder
	for ; j < len(cmd); j++ {
		c := cmd[j]
		switch {
		case c == '\'' || c == '"':
			h.literal = true
			k := strings.IndexByte(cmd[j+1:], c)
			if k < 0 {
				d.WriteString(cmd[j+1:])
				j = len(cmd)
			} else {
				d.WriteString(cmd[j+1 : j+1+k])
				j += k + 1
			}
		case c == '\\' && j+1 < len(cmd):
			h.literal = true
			j++
			d.WriteByte(cmd[j])
		case strings.IndexByte(" \t\n;&|()<>", c) >= 0:
			h.delim = d.String()
			return h, j - 1, h.delim != ""
		default:
			d.WriteByte(c)
		}
	}
	h.delim = d.String()
	return h, len(cmd) - 1, h.delim != ""
}

// skipBodies reads the bodies of the heredocs pending at cmd[pos:], one after
// the other, and returns where the command goes on. The body is data, except
// that one with an unquoted delimiter runs its command substitutions, which are
// returned to be read.
func skipBodies(cmd string, pos int, pending []heredoc) (next int, subs []string) {
	for _, h := range pending {
		for pos < len(cmd) {
			end := strings.IndexByte(cmd[pos:], '\n')
			line, after := cmd[pos:], len(cmd)
			if end >= 0 {
				line, after = cmd[pos:pos+end], pos+end+1
			}
			l := line
			if h.dash {
				l = strings.TrimLeft(l, "\t")
			}
			if l == h.delim {
				pos = after
				break
			}
			if !h.literal {
				for i := 0; i < len(line); i++ {
					switch {
					case line[i] == '\\':
						i++
					case isSubst(line, i):
						t, last := substAt(line, i)
						subs = append(subs, t)
						i = last
					}
				}
			}
			pos = after
		}
	}
	return pos, subs
}

// statements splits cmd into commands at ; & | newline outside quotes, and each
// command into words with the quotes removed. A # at the start of a word begins
// a comment, which is skipped to the end of its line, and a heredoc body is data:
// a quote in either does not open a string. A command substitution is returned as
// a statement of its own, so what it runs is read too.
func statements(cmd string) []stmt {
	var out []stmt
	var words []string
	var cur strings.Builder
	var pending []heredoc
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
				} else if isSubst(cmd, i) {
					t, last := substAt(cmd, i)
					out = append(out, stmt{sub: t})
					cur.WriteString(cmd[i : last+1])
					i = last
					continue
				}
				cur.WriteByte(cmd[i])
			}
		case isSubst(cmd, i):
			has = true
			t, last := substAt(cmd, i)
			out = append(out, stmt{sub: t})
			cur.WriteString(cmd[i : last+1])
			i = last
		case c == '#' && !has:
			// a comment: to the end of the line, which is not part of it.
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
		case c == '<' && i+1 < len(cmd) && cmd[i+1] == '<' && !(i+2 < len(cmd) && cmd[i+2] == '<') && (i == 0 || cmd[i-1] != '<'):
			if h, last, ok := readHeredoc(cmd, i); ok {
				flush()
				pending = append(pending, h)
				i = last
			} else {
				has = true
				cur.WriteByte(c)
			}
		case c == '&' && (i > 0 && (cmd[i-1] == '>' || cmd[i-1] == '<') || i+1 < len(cmd) && cmd[i+1] == '>'),
			c == '|' && i > 0 && cmd[i-1] == '>':
			// `2>&1`, `<&3`, `&>f` and `>|f` are redirections, not a separator.
			has = true
			cur.WriteByte(c)
		case c == '\n' && len(pending) > 0:
			end()
			var subs []string
			i, subs = skipBodies(cmd, i+1, pending)
			i-- // the loop's own i++ lands on the first byte after the bodies.
			pending = nil
			for _, t := range subs {
				out = append(out, stmt{sub: t})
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
