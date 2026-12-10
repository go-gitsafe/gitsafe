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
//	ghadvisory                ... --body-file <file>    --body-file=<file>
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
// ⛔ The command is parsed by a real shell parser (mvdan.cc/sh/v3, zsh and bash
// dialects) and its tree is walked; it is never scanned by hand. Every dialect
// that parses the text is walked, and a text that none parses is REFUSED. The
// walk enters command substitutions, process substitutions, subshells,
// functions, loops and case arms; `eval ...` and `sh|bash|zsh|dash|ksh -c '...'`
// are re-parsed as commands of their own, and so is the input of a shell fed by
// a heredoc or a here-string. Quotes, `$'..'`, backslashes, `$HOME`, `${HOME}`
// and `$PWD` (the directory the walk is in) are read; redirections are not
// words. `env -C d` / `--chdir d`, `cd`, `pushd`, `popd` and `git -C` move the
// directory. A shell that reads its script from a pipe, a redirection or the
// terminal (`echo ... | bash`, `sh -s`) is refused: it runs text the check cannot
// see. `source` / `.` are NOT refused (activating a virtual environment is a
// normal command): a stated limit, like every shell that reads a script file.
// Not covered: aliases, shell functions defined elsewhere, the contents of a
// script file (`sh script.sh`, `source f`), a message given by a stdin
// redirection, a `cat` pipe, `-m "$(cat ...)"`, a path held in a variable, a
// script produced by a substitution, `git merge` / `git notes` message files.
// The parser is built only when the text can involve a message file (commit or
// tag with -F/--file, --body-file, --notes-file, a nested shell, eval, trap).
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

// hitWhy is the reason of a true hit: a message file in the shared root. Every
// other reason is a refusal to guess (an unreadable command, a bound).
const hitWhy = "a message file directly in a scratchpad root is shared with every parallel agent of the session, and another one may have written it"

// Hit reports whether the finding is a message file in the shared root, as
// opposed to a command refused because it could not be read or exceeded a bound.
func (f Finding) Hit() bool { return f.Found() && f.Why == hitWhy }

// String says what was matched and why, so a scan can tell the causes apart.
func (f Finding) String() string {
	if f.Path != "" {
		return f.Match + " -> " + f.Path + ": " + f.Why
	}
	return f.Match + ": " + f.Why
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
	// MaxCommand is the longest command Check parses. A longer one that may
	// involve a message file or a shell is refused: parsing one just under the
	// hook's own 2 MiB input cap peaked at 892 MiB resident.
	//
	// ⛔ The size is the ROOT bound of the parser's recursion: a level of the tree
	// costs at least two bytes of text (`a|`, `! `), whatever the construct, and
	// the lexical depth of a text (quotes, comments, escapes) cannot be read
	// without the parser's own lexer. Four rounds counted a proxy and the next
	// shape got round it (operator chains, closers the parser ignores); a length
	// is not a proxy. At 8 KiB the deepest tree is about 4,000 levels and the worst
	// shape measured stays under 32 MiB resident.
	MaxCommand = 8 << 10
	// MaxMemory is the one byte budget of a Check: every string the walk builds
	// (each word, each text passed to eval or a shell, each tracked directory,
	// each copy of $PWD) is charged to it, and a command that would build more is
	// refused. ⛔ Bounding the named copy was not enough: a cd to a path built by
	// repeated expansion, with one $PWD per word, reached 1 GiB from 404 bytes.
	MaxMemory = 64 << 20
	// TreeFactor is the bytes of syntax tree charged for each byte of a script
	// the parser reads: the worst measured allocation of a reading of short
	// statements (`a;`) is about 405 bytes per script byte, garbage included.
	TreeFactor = 420
	// MaxSeen is how many nested texts a Check remembers as read clean.
	MaxSeen = 1024

	// MaxNest is how many openers ( [ { a text the parser reads may hold IN ALL,
	// closed or not, quoted or not: a one-byte level is the costliest (8 KiB of `(`
	// cost 104 MiB resident), and counting every opener, never subtracting a
	// closer, cannot be got round by a closer the parser ignores. Real commands
	// use under a hundred.
	MaxNest = 512

	// MaxName is the longest file name (NAME_MAX), so the longest tool name.
	MaxName = 255
	// ParseCost is the bytes charged for each reading of a text, whatever its
	// length: a parser and its buffers cost about 12 KiB before the first byte.
	ParseCost = 12 << 10
	// ExpansionCost is the bytes of syntax tree charged for each `$` of a script,
	// above the TreeFactor of its text: a parameter expansion costs the parser
	// 0.9 to 1.5 KiB for each reading, and the script is read twice.
	ExpansionCost = 3 << 10
)

// budget is what is left of the bounds.
type budget struct {
	resolves, bytes int
	mem             int // bytes charged to MaxMemory, on the heaviest reading
	deadline        time.Time
	seen            map[seenKey]struct{} // nested texts already read clean (depth, dir, text)
}

// resolveFn resolves a path; a test replaces it with one that never returns.
var resolveFn = resolve

// resolveWithin resolves p within what is left of the time; ok is false when it
// is not done by then (the goroutine is left to finish, the hook exits anyway).
func resolveWithin(p string, deadline time.Time) (string, bool) {
	if !time.Now().Before(deadline) {
		return "", false
	}
	left := time.Until(deadline)
	done := make(chan string, 1)
	fn := resolveFn // read here: the goroutine outlives a test that restores it
	go func() { done <- fn(p) }()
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

// gnuName gives the name of a GNU coreutils wrapper installed with a `g` prefix
// (gtimeout, genv, ... beside the BSD ones on macOS) as the wrapper itself.
func gnuName(name string) string {
	switch name {
	case "gtimeout", "genv", "gnice", "gnohup", "gstdbuf", "gxargs":
		return name[1:]
	}
	return name
}

// readerWords are the commands that read a message file, and hidden reports
// whether args, the operands of a command this check does not know, hold one
// of them (git only before a commit or tag word) together with a path that is a
// file directly in a scratchpad root. Such a command may run the reader, and
// this check cannot read how, so it is refused.
var readerWords = map[string]bool{"git": true, "ghissue": true, "ghpr": true, "ghrel": true, "ghrelease": true, "ghadvisory": true}

// inert are commands that print, list or move files and never run what they are
// given: a reader word among their operands (`echo git commit -F f`) is text.
var inert = map[string]bool{"echo": true, "printf": true, "cat": true, "ls": true, "rm": true, "cp": true,
	"mv": true, "mkdir": true, "touch": true, "head": true, "tail": true, "wc": true, "grep": true, "rg": true,
	"stat": true, "file": true, "true": true, "false": true, "test": true, "[": true, "basename": true,
	"dirname": true, "diff": true, "cmp": true, "sleep": true}

// commitLater reports whether a commit or tag word is among args, and a word
// that can be a file option (an F, or "fi" in any case, as the pre-check reads).
func commitLater(args []string) bool {
	commit, file := false, false
	for _, x := range args {
		if x == "commit" || x == "tag" || strings.Contains(x, unknown) {
			commit = true // an expansion the text does not give may be either
		}
		if strings.Contains(x, "F") || strings.Contains(strings.ToLower(x), "fi") {
			file = true
		}
	}
	return commit && file
}

func hidden(args []string, dir, home string) bool {
	// ⛔ The root rule, whatever the wrapper and whatever its arity: every word is
	// split again on blanks, quoted strings included, because a wrapper may take
	// the whole command line as one word (`watch 'git commit -F M'`, `su u -c
	// '...'`) or run what follows its own options; the words are then judged as a
	// set, never as an argument list this check would have to read the same way
	// the wrapper does.
	var words []string
	for _, a := range args {
		for _, f := range strings.Fields(a) {
			words = append(words, strings.Trim(f, `'"`+"`;|&()"))
		}
	}
	reader, scratch := false, false
	commit := false // a commit or tag word (or an unreadable expansion) at or after i
	for i := len(words) - 1; i >= 0; i-- {
		a := words[i]
		if a == "commit" || a == "tag" || strings.Contains(a, unknown) {
			commit = true
		}
		b := fold(strings.TrimPrefix(filepath.Base(a), "="))
		switch {
		case b == "git":
			reader = reader || commit
		case b == "git-commit" || b == "git-tag" || readerWords[b]:
			reader = true
		}
		for _, v := range []string{a, a[strings.IndexByte(a, '=')+1:]} {
			if p, ok := expandIn(v, home, dir); ok {
				if d := absolute(dir, p); InScratchRoot(d) && !durable(d, home) {
					scratch = true
				}
			}
		}
	}
	return reader && scratch
}

// unwrap skips a wrapper's own options and operands; ok is false when name is
// not a wrapper.
func unwrap(name string, a []string) (rest []string, ok bool) {
	valued := ""
	switch name {
	case "env":
		valued = "uCSPa" // -S is read by envSplit before this; kept so a lone -S never reads as a command
	case "command", "builtin", "nohup", "noglob", "nocorrect", "xcrun", "busybox":
	case "time":
		valued = "of" // /usr/bin/time -o file, -f format
	case "arch":
		// `arch -arch name cmd`: a one-dash word, so it is read here.
		if len(a) > 1 && a[0] == "-arch" {
			a = a[2:]
		}
	case "caffeinate":
		valued = "tw"
	case "exec":
		valued = "a"
	case "stdbuf":
		valued = "ioe"
	case "xargs":
		// J, R, S are BSD xargs. GNU -i, -l, -e take an attached value only, so
		// they are not here: `xargs -i git ...` runs git, with {} as its replace-str.
		valued = "ILnPsdEaJRS"
	case "nice":
		valued = "n"
	case "sudo":
		valued = "ughpCDRTUrt"
	case "timeout":
		valued = "sk"
	case "doas":
		valued = "uC"
	case "ionice":
		valued = "cnpPu" // -t / --ignore takes no value (ionice(1))
	case "setsid", "unbuffer":
	case "brief":
		// brief [flags] [--] command: flag parsing stops at the first operand and
		// `--` is not required (brief --help).
		valued = "n"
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
			if l, g := valuedIn(x, valued); l != 0 && g == "" {
				i++
			}
		case name == "env" && (isAssign(x) || x == "-"):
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
	switch wrapper {
	case "env":
		return opt == "unset" || opt == "chdir" || opt == "argv0" || opt == "default-search-path"
	case "xcrun":
		return opt == "sdk" || opt == "toolchain"
	case "timeout":
		return opt == "signal" || opt == "kill-after"
	case "stdbuf":
		return opt == "input" || opt == "output" || opt == "error"
	case "xargs":
		switch opt {
		case "arg-file", "delimiter", "max-args", "max-procs", "max-chars", "process-slot-var":
			return true // --eof and --max-lines take an attached value only (GNU xargs)
		}
	case "brief":
		return opt == "n"
	case "ionice":
		return opt == "class" || opt == "classdata" || opt == "pid" || opt == "pgid" || opt == "uid"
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
func targets(w *walker, name string, args []string, dir *string, home string) []target {
	var out []target
	switch name {
	case "git":
		d := *dir
		sub := ""
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "-C" && i+1 < len(args):
				// the same bound and charge as cd: each -C copies the directory
				// built so far, so many of them are quadratic if left free.
				if p, ok := w.dirOf("git -C", args[i+1], d); ok {
					d = absolute(d, p)
				} else if w.found.Found() {
					return nil
				}
				i++
			case a == "-c":
				i++
			case strings.HasPrefix(a, "-"):
				switch skip, known := gitGlobalOption(a); {
				case !known && !commitLater(args[i+1:]):
					// no commit or tag word follows: nothing to read, whatever the
					// option's arity.
					return nil
				case !known:
					// fail closed: an option this table does not know may take the
					// next word as its value, and that word would be read as the
					// subcommand; git itself refuses an unknown one, so no command
					// that works is refused here.
					w.found = refuse("git "+a, "a git option before the subcommand that this check does not know may take the next word as its value, so it cannot tell which subcommand follows; spell git's own global options (git help git) or put the option after the subcommand", "")
					return nil
				case skip:
					i++
				}
			default:
				sub = a
				if strings.Contains(a, unknown) {
					// an expansion the text does not give may be empty (the
					// next word is then the subcommand) or be the subcommand:
					// read the operands as a commit's, which refuses at worst a
					// path that would have been refused anyway.
					sub = "commit"
				}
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
	case "ghissue", "ghpr", "ghrel", "ghrelease", "ghadvisory":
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

// gitGlobalSeparate are git's global options whose value is the next word when
// it is not attached with `=`; gitGlobalPlain take none; gitGlobalAttached take
// only an attached one. The lists are the options of `git help git` for git
// 2.54.0 (Apple Git-157): its synopsis, plus --literal-pathspecs,
// --glob-pathspecs, --noglob-pathspecs, --icase-pathspecs, --list-cmds and
// --attr-source from its option list, and --super-prefix, which the source
// reads (handle_options in git.c) and the page does not list. -C and -c are
// read by targets itself. Anything else is refused, not guessed.
var (
	gitGlobalSeparate = map[string]bool{"git-dir": true, "work-tree": true, "namespace": true,
		"config-env": true, "super-prefix": true, "attr-source": true, "shallow-file": true}
	gitGlobalPlain = map[string]bool{"version": true, "help": true, "paginate": true, "no-pager": true,
		"no-replace-objects": true, "no-lazy-fetch": true, "no-optional-locks": true, "no-advice": true,
		"bare": true, "html-path": true, "man-path": true, "info-path": true, "exec-path": true,
		"literal-pathspecs": true, "no-literal-pathspecs": true, "glob-pathspecs": true, "noglob-pathspecs": true, "icase-pathspecs": true}
	gitGlobalAttached = map[string]bool{"exec-path": true, "list-cmds": true}
)

// gitGlobalOption reads one option word before git's subcommand. skip says the
// next word is its value; known is false for an option git's list does not hold.
func gitGlobalOption(a string) (skip, known bool) {
	switch a {
	case "-v", "-h", "-p", "-P":
		return false, true
	}
	if !strings.HasPrefix(a, "--") {
		return false, false
	}
	name, _, has := strings.Cut(a[2:], "=")
	switch {
	case has && (gitGlobalSeparate[name] || gitGlobalAttached[name]):
		return false, true
	case !has && gitGlobalSeparate[name]:
		return true, true
	case !has && gitGlobalPlain[name]:
		return false, true
	}
	return false, false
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

// Advice is what to do instead, printed with a refusal.
const Advice = `Parallel agents of one session share the scratchpad root, so a message file
written directly in it can be read, or overwritten, by another agent. Write it
where only you use it:

    <your clone>/.git/msg-<topic>.txt   (git rev-parse --git-dir), or
    a subdirectory of your own, or ~/Documents/VCS/GIT/localhost/

and pass that path to -F / --file / --body-file. A path through an unexpanded
$VAR or a command substitution cannot be read here and is not judged. A command
this check cannot parse as shell is refused too: write it plainly.`
