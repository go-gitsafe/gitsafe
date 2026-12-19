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
//	orgedit                   ... --body-file <file>    --commit-file <file>
//	ghrepo                    ... --description-file <file>
//
// (also with one dash, as the fleet shims accept; and the abbreviations of
// --file that git accepts), and the same for `git merge|notes|commit-tree` and
// the dashed programs (`git-commit`, `git-merge`, ...),
// when the file, after symlinks, is a direct child of a directory named
// `scratchpad` under a `claude-*` directory. A reader that is not a top-level
// simple command, an option it does not know, and a path it cannot read as one
// absolute clean literal word are refused too (see the allowlist below). A path
// over MaxPath bytes is refused: it is not resolved, and a hook that times out
// lets the command through.
//
// # What it does NOT refuse
//
// A subdirectory of the scratchpad root (`scratchpad/<agent>/msg`), a clone's
// `.git/`, anything under ~/Documents/VCS/GIT/localhost/ (even below a directory
// named `claude-*`), and `-` (stdin). Not covered: a file read by redirection.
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
// and `$PWD` are read; redirections are not words. A shell that reads its script from a pipe, a redirection or the
// terminal (`echo ... | bash`, `sh -s`) is refused: it runs text the check cannot
// see. `source` / `.` are NOT refused (activating a virtual environment is a
// normal command): a stated limit, like every shell that reads a script file.
// Not covered: aliases (the shell's and git's) and shell functions defined
// elsewhere, the contents of a script file (`sh script.sh`, `source f`), a
// message given by a stdin redirection, a `cat` pipe, `-m "$(cat ...)"`, a script
// produced by a substitution, and `git commit -t <file>`: a template is opened in
// an editor, and git aborts a commit whose message is the template unchanged.
// The parser is built only when the text can involve a message file (a git
// subcommand that reads one or runs a command, or an alias, with -F/--file; a
// fleet tool's --body-file, --notes-file, --commit-file or --description-file; a
// nested shell, eval, trap) or holds an expansion, an escape, a brace or a
// character outside ASCII.
//
// # Bounds
//
// Work is bounded and fails CLOSED: more than MaxResolves resolved paths,
// MaxBytes of paths, nesting deeper than MaxDepth, or MaxTime spent are all
// refused with a reason, because a hook that times out lets the command through.
//
// ⛔ It is an ALLOWLIST (round 19): a reader is read only as a top-level simple
// command, and every message-file argument must be one literal word, absolute
// and clean (no escape, expansion, glob, tilde or glued redirection; quotes only
// around the whole word, with nothing but plain characters and blanks inside).
// A path through `$VAR`, `~` or a relative path is refused, not judged. A
// reader token anywhere else in the line (a wrapper, a shell string, a
// function, a subshell) is refused with no path reconstruction.
// A file that does not exist yet is judged by its directory, resolved through
// symlinks (symlinks ARE followed: a link to a scratchpad-root file is refused).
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

// inert are commands that print, list or move files and never run what they are
// given: a reader word among their operands (`echo git commit -F f`) is text.
var inert = map[string]bool{"echo": true, "printf": true, "cat": true, "ls": true, "rm": true, "cp": true,
	"mv": true, "mkdir": true, "touch": true, "head": true, "tail": true, "wc": true, "grep": true, "rg": true,
	"stat": true, "file": true, "true": true, "false": true, "test": true, "[": true, "basename": true,
	"dirname": true, "diff": true, "cmp": true, "sleep": true,
	// the fleet's ledger of lessons, its tracker search, its leases and its search
	// of the fleet's commands take prose that quotes commands; the only programs
	// they start are `go list` (priorart) and `git -C dir` with words of their own
	// (agentsync, fleetverbs).
	"recur": true, "priorart": true, "agentsync": true, "fleetverbs": true}

// commitLater reports whether args, the words after git, can run a subcommand
// that reads a message file and hold a word that can be its file option.
func commitLater(args []string) bool {
	return readerAfter(args) && anyWord(withoutMessages(args), fileOption)
}

// withoutMessages is args less the text given to -m (alone or ending a cluster)
// or --message, as the next word or in the same one (`-m"text"`,
// `--message="text"`), when that text is prose: such a word is never an option,
// and it may well name one ("refuse --file"). Nothing is dropped when a
// subcommand that runs a command is there, or an alias: the same word may then
// be a command line.
func withoutMessages(args []string) []string {
	if anyWord(args, runsCommands) {
		return args
	}
	out := make([]string, 0, len(args))
	for i, a := range args {
		if i > 0 && takesMessage(args[i-1]) && prose(a) || prose(attachedMessage(a)) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// prose reports whether a starts with a letter and holds a blank.
func prose(a string) bool {
	return a != "" && isLetter(a[0]) && strings.Contains(a, " ")
}

// attachedMessage is the text an option word gives to --message or -m in the
// same word, "" when there is none. The letters before the m are flags, or an
// option whose value then is the rest of the word: a text either way, unless one
// of them is F.
func attachedMessage(a string) string {
	if text, ok := strings.CutPrefix(a, "--message="); ok {
		return text
	}
	if len(a) < 2 || a[0] != '-' {
		return ""
	}
	for i := 1; i < len(a) && isLetter(a[i]) && a[i] != 'F'; i++ {
		if a[i] == 'm' {
			return a[i+1:]
		}
	}
	return ""
}

// takesMessage reports whether the option a gives the next word to -m.
func takesMessage(a string) bool {
	return a == "--message" || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "m")
}

// runsCommands reports whether a word after git is a subcommand that runs a
// command given as an operand, or defines an alias, which may run any.
func runsCommands(a string) bool {
	switch a {
	case "rebase", "submodule", "bisect", "filter-branch":
		return true
	}
	return definesAlias(a)
}

// readerAfter reports whether the words after git can name a reader subcommand:
// one is there literally (wherever it is: the arity of what precedes may be
// misread), an alias is defined, or an expansion the text does not give, a brace
// list or a glob stands where the subcommand is read (`{commit,-F,M}` is three
// words). An expansion after a literal subcommand is an
// operand (`git diff "$base"`), unless an option this check does not know came
// first and may have taken that word as its value.
func readerAfter(args []string) bool { return readersAfter(args)[0] }

// readersAfter is readerAfter for every tail of args: the element i is about
// args[i:]. It reads each word once, from the last to the first, because a line
// may hold a git word at every place (a `$PWD` that repeats one, 80 times over)
// and reading each tail again took a minute on a command of 4 KB.
func readersAfter(args []string) []bool {
	out := make([]bool, len(args)+1)
	// next is the answer for the words after this one, given what came before
	// them: whether an option takes the next word as its value ([1][...]), and
	// whether an option this check does not know was met ([...][1]).
	var next [2][2]bool
	named := false
	for i := len(args) - 1; i >= 0; i-- {
		x := args[i]
		named = named || readerSubs[x] || definesAlias(x)
		given := !strings.Contains(x, unknown)
		option, glob := strings.HasPrefix(x, "-"), strings.ContainsAny(x, "{*?[")
		skip, known := x == "-C" || x == "-c", true
		if option && !skip {
			skip, known = gitGlobalOption(x)
		}
		var at [2][2]bool
		for unsure := range 2 {
			at[1][unsure] = !given || next[0][unsure]
			switch {
			case !given:
				at[0][unsure] = true
			case option:
				at[0][unsure] = next[bit(skip)][unsure|bit(!known)]
			case glob:
				at[0][unsure] = true
			default:
				at[0][unsure] = unsure == 1 && next[0][1]
			}
		}
		next = at
		out[i] = named || at[0][0]
	}
	return out
}

// bit is 1 for true.
func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// definesAlias reports whether a git configuration setting can define an alias,
// which may run any command.
func definesAlias(v string) bool {
	return strings.Contains(strings.ToLower(v), "alias.")
}

// anyWord reports whether is holds for a word of args.
func anyWord(args []string, is func(string) bool) bool {
	for _, a := range args {
		if is(a) {
			return true
		}
	}
	return false
}

// optionIsFile reports whether s, which starts with a dash, can be read by git
// as its file option: a short cluster with an F in it, or --file or any
// abbreviation of it (git accepts every unique one, so `--f` too).
func optionIsFile(s string) bool {
	long := strings.HasPrefix(s, "--")
	name := strings.TrimPrefix(s[1:], "-")
	most := len(name)
	if long {
		most = min(most, len("file")+1) // enough to tell; a run of dashes is read once per dash
	}
	end := 0
	for end < most && (isLetter(name[end]) || name[end] >= '0' && name[end] <= '9' || long && name[end] == '-') {
		end++
	}
	name = name[:end]
	if long {
		return name != "" && strings.HasPrefix("file", name)
	}
	return strings.Contains(name, "F")
}

// unquoted drops the quotes of a word, and spreadList spells a brace list as the
// words it may become. Each is built once: they run on every word.
var (
	unquoted   = strings.NewReplacer("'", "", `"`, "")
	spreadList = strings.NewReplacer("{", " ", ",", " ", "}", " ")
)

// optionText is the readings of a word whose quotes are still in it (a nested
// command line) or that holds an expansion the text does not give: with the
// expansion empty, and with the expansion ending a word.
func optionText(x string) []string {
	x = unquoted.Replace(x)
	if !strings.Contains(x, unknown) {
		return []string{x}
	}
	return []string{strings.ReplaceAll(x, unknown, ""), strings.ReplaceAll(x, unknown, " ")}
}

// escaped reports whether a word still holds a shell escape or expansion, so a
// nested shell may make other characters of it than the ones written.
func escaped(x string) bool { return strings.ContainsAny(x, "\\$`") }

// fileOption reports whether a word can hold git's file option. A dash counts
// where a word can start: first, or after a byte that is not part of a name
// (`{-F,M}`, `x=-F`, the -F of a quoted command line).
func fileOption(x string) bool {
	for _, t := range optionText(x) {
		if escaped(t) && (strings.Contains(t, "F") || strings.Contains(strings.ToLower(t), "fi")) {
			return true
		}
		t = strings.ReplaceAll(t, `\`, "")
		for i := 0; i < len(t); i++ {
			if t[i] == '-' && (i == 0 || !isNameByte(t[i-1]) && t[i-1] != '/') && optionIsFile(t[i:]) {
				return true
			}
		}
	}
	return false
}

// toolFileOption reports whether a word can hold the file option of a fleet tool
// (--body-file, --notes-file, ...).
func toolFileOption(x string) bool {
	for _, t := range optionText(x) {
		t = strings.ToLower(t)
		if strings.Contains(strings.ReplaceAll(t, `\`, ""), "-fi") || escaped(t) && strings.Contains(t, "fi") {
			return true
		}
	}
	return false
}

// readerSubs are the git subcommands that read a message file or run a command
// that may (rebase -x, submodule foreach, bisect run, filter-branch).
var readerSubs = map[string]bool{"commit": true, "tag": true, "notes": true, "merge": true,
	"commit-tree": true, "rebase": true, "submodule": true, "bisect": true, "filter-branch": true}

// readerSubWords are the substrings the pre-check looks for: the keys of
// readerSubs (commit also covers commit-tree and git-commit). A test holds them
// together.
var readerSubWords = []string{"commit", "tag", "notes", "merge", "rebase", "submodule", "bisect", "filter-branch"}

// ⛔ The allowlist. A message-file reader is judged only as a top-level simple
// command with literal arguments; a reader token anywhere else in a line is
// refused (elsewhere), whatever the wrapper and whatever its arity, because
// nothing here reconstructs a path or the way a wrapper runs its operands.
//
// elsewhere reports whether args, the words of a command that is not a reader,
// hold a reader token: every word is split again on blanks, quoted strings
// included, because a wrapper may take the whole command line as one word
// (`watch 'git commit -F M'`, `su u -c '...'`). git counts before a reader
// subcommand (readerAfter); git-commit and the other dashed forms, and the fleet
// tools, count alone. Unless strict, a word that can be the file option of that
// reader must be there too. A brace list is read as written and as the words it
// may become.
func elsewhere(args []string, strict bool) bool {
	if readerAmong(args, strict) {
		return true
	}
	spread, lists := make([]string, len(args)), false
	for i, a := range args {
		if braceList(a) {
			a, lists = spreadList.Replace(a), true
		}
		spread[i] = a
	}
	return lists && readerAmong(spread, strict)
}

// braceList reports whether a may hold a brace list, which makes several words.
func braceList(a string) bool { return strings.Contains(a, "{") && strings.Contains(a, ",") }

// readerAmong is elsewhere for one reading of the words.
func readerAmong(args []string, strict bool) bool {
	var words []string
	file, toolFile := strict, strict
	for _, a := range args {
		for _, f := range strings.Fields(a) {
			words = append(words, strings.Trim(f, glue))
			file = file || fileOption(f)
			toolFile = toolFile || toolFileOption(f)
		}
	}
	after := readersAfter(words)
	for i, a := range words {
		b := commandIn(a)
		is := func(name string) bool {
			// -x'git commit': a short option and its value are one word.
			return b == name || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(b, name)
		}
		if file && is("git") && (strict || after[i+1]) {
			return true
		}
		for name := range dashedReaders {
			if file && is(name) {
				return true
			}
		}
		for name := range ghTools {
			if toolFile && is(name) {
				return true
			}
		}
	}
	return false
}

// glue are the characters that can stand between a command name and what is
// written against it: quotes and the shell's separators.
const glue = `'"` + "`;|&()"

// commandIn is the command name a word can end with: what follows the last
// quote, separator or `=` (`--exec='git`, `true;git`, `gc=git`), as a folded base
// name.
func commandIn(a string) string {
	a = a[strings.LastIndexAny(a, glue+"=")+1:]
	return fold(filepath.Base(a))
}

// dashedReaders are the dashed forms of the git commands that read a message
// file: programs of their own in git's exec path.
var dashedReaders = map[string]bool{"git-commit": true, "git-tag": true, "git-merge": true,
	"git-notes": true, "git-commit-tree": true}

// ghTools are the fleet programs that read a message file, each with its own
// flags for one.
var ghTools = map[string][]string{
	"ghissue": {"body-file"}, "ghpr": {"body-file"}, "ghadvisory": {"body-file"},
	"ghrel": {"notes-file"}, "ghrelease": {"notes-file"},
	"orgedit": {"body-file", "commit-file"}, "ghrepo": {"description-file"},
}

// toolFileFlags are the flags of ghTools, for the pre-check. A test holds them
// together.
var toolFileFlags = []string{"body-file", "notes-file", "commit-file", "description-file"}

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
		case (name == "env" || name == "sudo") && isAssign(x) || name == "env" && x == "-":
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

// InScratchRoot reports whether p is a file directly in a scratchpad root. Case
// is ignored, as the default macOS volume does: SCRATCHPAD is the same directory.
func InScratchRoot(p string) bool {
	d := filepath.Dir(p)
	if fold(filepath.Base(d)) != "scratchpad" {
		return false
	}
	for _, c := range strings.Split(d, string(filepath.Separator)) {
		if strings.HasPrefix(fold(c), "claude-") {
			return true
		}
	}
	return false
}

// target is a message file a command reads, the directory a relative path is
// judged against, and the text that named it.
type target struct {
	path  string
	lit   bool // spelled as one literal word, or wholly between one pair of quotes
	match string
}

// refuseOpt records a refusal about one reader command.
func (w *walker) refuseOpt(match, why string) []target {
	w.found = refuse(match, why, "")
	return nil
}

// subOptions are the options of one git subcommand. ⛔ One table each, exact:
// -s is a flag of commit and takes a value in merge, --squash the reverse, and a
// table shared between them read a -F as the value of the option before it.
type subOptions struct {
	valued   string // short options whose value is the rest of the word, or the next one
	attached string // short options whose optional value is the rest of the word only
	flags    string // short options without a value
	// long options: true when the value is the next word unless attached with `=`.
	long map[string]bool
}

// longTable builds subOptions.long from two lists.
func longTable(valued, flags string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(flags) {
		m[n] = false
	}
	for _, n := range strings.Fields(valued) {
		m[n] = true
	}
	return m
}

// readerOptions are the options git 2.54.0 lists for each reader (git <sub> -h;
// for notes, the union of its subcommands). -F is not in the short lists: it is
// read by itself. Anything else, abbreviations included, is refused: git accepts
// any unique prefix, and what this check does not spell exactly it cannot read
// with certainty.
var readerOptions = map[string]subOptions{
	"commit": {"mcCtU", "Su", "apeinoqsvzh", longTable(
		"file message reedit-message reuse-message fixup squash trailer template cleanup author date "+
			"pathspec-from-file unified inter-hunk-context",
		"all patch reset-author short branch porcelain long null signoff verbose quiet edit amend post-rewrite "+
			"include only untracked-files interactive status gpg-sign dry-run allow-empty allow-empty-message "+
			"verify pathspec-file-nul ahead-behind help")},
	"tag": {"mu", "n", "asfdvleih", longTable(
		"file message trailer cleanup local-user contains no-contains merged no-merged sort points-at format",
		"list delete verify annotate edit sign force create-reflog column omit-empty color ignore-case help")},
	"merge": {"msX", "S", "nevqh", longTable(
		"file message strategy strategy-option into-name cleanup",
		"stat summary compact-summary log squash commit edit ff ff-only rerere-autoupdate verify-signatures "+
			"verbose quiet abort quit continue allow-unrelated-histories progress gpg-sign autostash "+
			"overwrite-ignore signoff verify help")},
	"notes": {"mcCs", "", "efvqnh", longTable(
		"file message reedit-message reuse-message strategy ref for-rewrite",
		"edit allow-empty force separator stripspace verbose quiet commit abort stdin from-stdin "+
			"ignore-missing dry-run help")},
	"commit-tree": {"pm", "S", "h", longTable("", "gpg-sign help")},
}

// longOption reads the name of a long option of sub: known says git lists it,
// next that its value is the next word when none is attached. A `no-` form
// takes no value, whatever the option it negates takes.
func longOption(sub, name string) (known, next bool) {
	long := readerOptions[sub].long
	if next, known = long[name]; known {
		return known, next
	}
	if base, no := strings.CutPrefix(name, "no-"); no {
		_, known = long[base]
	}
	return known, false
}

// targets lists the message files one command reads. ⛔ It is called for a
// reader at the top level of the line only; whatever it cannot read exactly it
// refuses (w.found) rather than allows.
func targets(w *walker, name string, args []string, info []wi) []target {
	var out []target
	fuzzy := func() bool {
		for _, x := range info {
			if x.fuzzy {
				w.refuseOpt(name, "an unquoted expansion, glob or brace list among a message reader's words may become other words, so this check cannot tell what the reader is given; quote it or spell it out")
				return true
			}
		}
		return false
	}
	lit := func(i int) bool { return i < len(info) && (info[i].lit || info[i].quoted) }
	switch name {
	case "git":
		sub := ""
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "-C" && i+1 < len(args):
				i++ // the directory does not matter: the path must be absolute
			case a == "-c":
				if i+1 < len(args) {
					if strings.Contains(args[i+1], "!") || definesAlias(args[i+1]) {
						return w.refuseOpt("git -c "+args[i+1], "a git alias can run any command, so this check cannot tell what a command with one reads; do not define an alias on the command line")
					}
				}
				i++
			case strings.HasPrefix(a, "--exec-path="):
				return w.refuseOpt("git "+a, "--exec-path changes which git-commit runs, so this check cannot tell what it reads")
			case strings.HasPrefix(a, "-"):
				if strings.HasPrefix(a, "--config-env") && (definesAlias(a) || i+1 < len(args) && definesAlias(args[i+1])) {
					return w.refuseOpt("git "+a, "a git alias can run any command, so this check cannot tell what a command with one reads; do not define an alias on the command line")
				}
				switch skip, known := gitGlobalOption(a); {
				case !known && !commitLater(args[i:]):
					// no reader word follows: nothing to read, whatever the
					// option's arity.
					return nil
				case !known:
					// fail closed: an option this table does not know may take the
					// next word as its value, and that word would be read as the
					// subcommand; git itself refuses an unknown one, so no command
					// that works is refused here.
					return w.refuseOpt("git "+a, "a git option before the subcommand that this check does not know may take the next word as its value, so it cannot tell which subcommand follows; spell git's own global options (git help git) or put the option after the subcommand")
				case skip:
					i++
				}
			default:
				sub = a
				given := !strings.Contains(a, unknown)
				if (!given || i < len(info) && info[i].fuzzy) && anyWord(args[i:], fileOption) {
					// it may be any subcommand, or several words
					// (`{commit,-F,M}`), so no option table applies.
					return w.refuseOpt("git "+a, "the git subcommand is an expansion, a glob or a brace list and a file option is there, so this check cannot tell what reads the file; write the subcommand out")
				}
				args = args[i+1:]
				if i+1 <= len(info) {
					info = info[i+1:]
				} else {
					info = nil
				}
				if !given {
					fuzzy() // a later expansion may hold the file option
					return nil
				}
			}
			if sub != "" {
				break
			}
		}
		if !readerSubs[sub] || fuzzy() {
			return nil
		}
		switch sub {
		case "rebase", "submodule", "bisect", "filter-branch":
			if w.chargeWords(args) && elsewhere(args, false) {
				return w.refuseOpt("git "+sub, "git "+sub+" runs a command given as an operand (-x, foreach, run, --*-filter) and this check does not read it; run the reader directly")
			}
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
				if name == "file" {
					if has {
						out = append(out, target{val, lit(i), "git " + sub + " " + a})
					} else if i+1 < len(args) {
						out = append(out, target{args[i+1], lit(i + 1), "git " + sub + " " + a + " " + args[i+1]})
						i++
					}
					continue
				}
				if optionIsFile(a) {
					return w.refuseOpt("git "+sub+" "+a, "an abbreviation of --file is not read here; spell --file in full")
				}
				known, next := longOption(sub, name)
				if !known {
					return w.refuseOpt("git "+sub+" "+a, "an option of git "+sub+" that this check does not know exactly (git also accepts any unique abbreviation of a long option, and it may be --file) is refused; spell the option in full (git help "+sub+")")
				}
				if !has && next {
					i++ // its value is a word, not an option.
				}
			case strings.HasPrefix(a, "-") && len(a) > 1:
				if unknownShort(sub, a) {
					return w.refuseOpt("git "+sub+" "+a, "a short option of git "+sub+" that this check does not know is refused; see git help "+sub)
				}
				v, sep, isF, skip := shortCluster(sub, a)
				switch {
				case isF && !sep:
					out = append(out, target{v, lit(i), "git " + sub + " " + a})
				case isF && i+1 < len(args):
					out = append(out, target{args[i+1], lit(i + 1), "git " + sub + " " + a + " " + args[i+1]})
					i++
				case skip:
					i++
				}
			}
		}
	default:
		// ⛔ Each fleet tool's own flags (ghTools): ghrel and ghrelease take
		// --notes-file and have no --body-file (their --help). The fleet shims also
		// accept one dash. A name that is not a reader has no flag and reads nothing.
		flags := ghTools[name]
		if flags == nil || fuzzy() {
			return nil
		}
		for i := 0; i < len(args); i++ {
			a := args[i]
			n := strings.TrimLeft(a, "-")
			if n == a || len(a)-len(n) > 2 {
				continue
			}
			f, val, has := strings.Cut(n, "=")
			read := false
			for _, flag := range flags {
				read = read || f == flag
				if f != flag && len(f) >= 3 && f != strings.TrimSuffix(flag, "-file") && strings.HasPrefix(flag, f) {
					return w.refuseOpt(name+" "+a, "an abbreviation of --"+flag+" is not read here; spell it in full")
				}
			}
			if !read {
				continue
			}
			if has {
				out = append(out, target{val, lit(i), name + " " + a})
			} else if i+1 < len(args) {
				out = append(out, target{args[i+1], lit(i + 1), name + " " + a + " " + args[i+1]})
				i++
			}
		}
	}
	return out
}

// unknownShort reports whether a short-option cluster of sub holds a letter git
// does not list for it, before an option that takes the rest as its value.
func unknownShort(sub, a string) bool {
	o := readerOptions[sub]
	for j := 1; j < len(a); j++ {
		c := a[j]
		if c == 'F' || strings.IndexByte(o.valued+o.attached, c) >= 0 {
			return false
		}
		if strings.IndexByte(o.flags, c) < 0 {
			return true
		}
	}
	return false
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

// shortCluster reads a cluster of short options of a reader subcommand. isF
// says -F is in it: v is the attached value, or sep says the value is the next
// word. skip says the cluster ends in an option whose value is the next word,
// which is not an option. An option with an optional value (commit -S and -u,
// tag -n) takes only an attached one, so it never swallows the next word.
func shortCluster(sub, a string) (v string, sep, isF, skip bool) {
	v, sep, isF = shortF(sub, a)
	return v, sep, isF, !isF && valuedShort(sub, a)
}

// shortValued are the short options of a reader subcommand that take a value, and
// those whose value, when given, is attached.
func shortValued(sub string) (valued, optional string) {
	o := readerOptions[sub]
	return o.valued, o.attached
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
// caller refuses the path.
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

and pass that path to -F / --file / --body-file as ONE literal, absolute, clean
word (no $VAR, ~, escape, glob or relative path; a path with a blank goes wholly
between quotes, as the word after the option), run the reader directly (not
through a wrapper, a shell string, a function or a subshell), and spell its
options in full. A command this check cannot parse as shell is refused too:
write it plainly.`
