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
//	(a) an argument that is a path under the root whose FIRST segment below the
//	    root holds a glob metacharacter (* ? [):
//	        ls -d <root>/go-zpkg-*     stat <root>/go-*/     cat <root>/*/.git/HEAD
//	(b) find or fd whose directory operand is the root itself or an ancestor of
//	    it, with a pattern: find -name/-iname/-path/-ipath/-wholename/-iwholename
//	    holding a metacharacter, find -regex/-iregex (any), fd's positional
//	    pattern (any: fd matches a substring, so a bare prefix is a search).
//
// # What it does not refuse
//
// A glob INSIDE one clone, `go test ./...`, an exact path, `find <one clone>
// -name '*.hcl'`, a glob under a directory that is not the root. The rule is
// about listing the root, not about globs.
//
// # Limits
//
// The root is read from $HOME. The working directory is carried across the
// segments of ONE command line: a cd or pushd to the root, or to a directory
// above it, makes a later bare unquoted word (`cd <root> && ls go-*`) and a
// find or fd with no directory operand read as the root. A gate that read only
// the first word of each segment would be switched off by typing `cd`. Anything
// else forgets the directory (a cd elsewhere, popd, `cd -`, a variable), and
// the cwd of an earlier command line is unknown: every doubt allows. A find or
// fd depth limit that stops at the root (find -maxdepth N, fd --max-depth N,
// N no deeper than the root) never lists it and is allowed. There is NO
// escape: the two ways out in [Advice] are cheaper than the search.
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

// Check reports whether cmd lists the clone root under home ($HOME). With no
// home it cannot place the root and allows.
func Check(cmd, home string) Finding {
	home = path.Clean(home)
	if home == "." || home == "/" {
		return Finding{}
	}
	root := path.Join(home, rootRel)
	cwd := ""
	for _, part := range segments(shellcmd.StripQuotedHeredocs(cmd)) {
		fields := openingGone(strings.Fields(part))
		for _, tok := range fields {
			if f := globbedFirstSegment(tok, home, root); f.Found() {
				return f
			}
		}
		if cwd != "" {
			if f := relativeGlob(fields, cwd, home, root); f.Found() {
				return f
			}
		}
		if f := searchedRoot(fields, home, root, cwd); f.Found() {
			return f
		}
		cwd = nextCwd(fields, cwd, home, root)
	}
	return Finding{}
}

// openingGone drops a leading ( or { so that `(cd <root> && ls go-*)` reads
// like the unwrapped command.
func openingGone(fields []string) []string {
	if len(fields) > 0 {
		fields[0] = strings.TrimLeft(fields[0], "({")
		if fields[0] == "" {
			return fields[1:]
		}
	}
	return fields
}

// nextCwd is the working directory after this segment: cwd carried across the
// segments of one command line. It is known ("" when not) only when a cd or
// pushd went to the root or to a directory above it, the places from which a
// bare word can name a clone-root entry. Every other cd, and popd, forget it:
// a doubt allows.
func nextCwd(fields []string, cwd, home, root string) string {
	i := 0
	for i < len(fields) && strings.Contains(fields[i], "=") && !strings.HasPrefix(fields[i], "-") {
		i++
	}
	if i >= len(fields) {
		return cwd
	}
	switch fields[i] {
	case "cd", "pushd":
	case "popd":
		return ""
	default:
		return cwd
	}
	target := ""
	for _, a := range fields[i+1:] {
		if a == "--" {
			continue
		}
		if a == "-" {
			return ""
		}
		if !strings.HasPrefix(a, "-") {
			target = strings.Trim(a, `"'`)
			break
		}
	}
	abs := home
	if target != "" {
		var ok bool
		abs, ok = expand(target, home)
		if !ok {
			// A relative target joins the known cwd; with none, or for a word
			// the shell expands ($X, ~user), the result is never the root or
			// an ancestor of it, so the directory is forgotten.
			abs = path.Join(cwd, target)
		}
	}
	if abs == "/" || abs == root || strings.HasPrefix(root, abs+"/") {
		return abs
	}
	return ""
}

// relativeGlob is shape (a) for a bare word when the working directory is the
// root or above it: after `cd <root>`, `ls go-*` lists the root. Only an
// unquoted word expands, so a quoted one (a grep pattern) is left alone.
func relativeGlob(fields []string, cwd, home, root string) Finding {
	for _, tok := range fields {
		if tok == "" || strings.ContainsAny(tok[:1], "-\"'/~$") {
			continue
		}
		f := globbedFirstSegment(path.Join(cwd, tok), home, root)
		if f.Found() {
			f.Match = tok + " (in " + cwd + ")"
			return f
		}
	}
	return Finding{}
}

// globbedFirstSegment is shape (a).
func globbedFirstSegment(tok, home, root string) Finding {
	abs, _ := expand(strings.Trim(tok, `"'`), home)
	rest, below := strings.CutPrefix(abs, root+"/")
	if !below {
		return Finding{}
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	if !strings.ContainsAny(rest, "*?[") {
		return Finding{}
	}
	return Finding{"glob", tok, "a glob in the first path segment below the clone root lists thousands of clones other sessions are working in, and the listing is truncated"}
}

// searchedRoot is shape (b).
func searchedRoot(fields []string, home, root, cwd string) Finding {
	name, args := searchCommand(fields)
	var dirs []string
	var hit string
	depth := -1
	switch name {
	case "find":
		dirs, hit, depth = findOperands(args)
	case "fd", "fdfind":
		dirs, hit, depth = fdOperands(args)
	}
	if hit == "" {
		return Finding{}
	}
	if len(dirs) == 0 && cwd != "" {
		dirs = []string{cwd}
	}
	for _, d := range dirs {
		d = strings.Trim(d, `"'`)
		abs, ok := expand(d, home)
		if !ok && cwd != "" {
			abs, ok = path.Join(cwd, d), true
		}
		if !ok || !(abs == root || abs == "/" || strings.HasPrefix(root, abs+"/")) {
			continue
		}
		// A depth that stops at the root never lists what is in it.
		if depth >= 0 && depth <= distance(abs, root) {
			continue
		}
		return Finding{"search", name + " " + d + " … " + hit, name + " starts at the clone root or above it and matches by pattern: it descends into every clone there, lists thousands of clones other sessions are working in and prints far more than the one wanted. Run it in the ONE clone (" + name + " <root>/<org>-<repo> …), or stop it above the root with " + name + "'s depth limit (find -maxdepth N, fd --max-depth N, N no deeper than the root itself)"}
	}
	return Finding{}
}

// distance is how many directories deep root lies below its ancestor abs.
func distance(abs, root string) int {
	if abs == "/" {
		return strings.Count(root, "/")
	}
	return strings.Count(root, "/") - strings.Count(abs, "/")
}

// wrappers may precede the command they run.
var wrappers = map[string]bool{"exec": true, "command": true, "sudo": true, "time": true, "nice": true, "env": true, "nohup": true, "--": true}

// searchCommand is the find or fd command word (the first word, or one that
// follows `--` or a wrapper) and its arguments; "" and none when there is no
// such command.
func searchCommand(fields []string) (name string, args []string) {
	for i, f := range fields {
		switch path.Base(f) {
		case "find", "fd", "fdfind":
			if allAssignments(fields[:i]) || wrappers[fields[i-1]] || wrappers[path.Base(fields[i-1])] {
				return path.Base(f), fields[i+1:]
			}
		}
	}
	return "", nil
}

// allAssignments reports whether every word is a NAME=value prefix (true of no
// words at all).
func allAssignments(words []string) bool {
	for _, w := range words {
		if !strings.Contains(w, "=") || strings.HasPrefix(w, "-") {
			return false
		}
	}
	return true
}

// findOperands returns find's directory operands, the first pattern operand
// that makes it a search ("" when none) and its -maxdepth (-1 when none).
func findOperands(args []string) (dirs []string, hit string, depth int) {
	depth = -1
	i := 0
	for i < len(args) && (args[i] == "-H" || args[i] == "-L" || args[i] == "-P" || strings.HasPrefix(args[i], "-O")) {
		i++
	}
	for ; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") || a == "(" || a == `\(` || a == "!" {
			break
		}
		dirs = append(dirs, a)
	}
	for ; i < len(args); i++ {
		switch args[i] {
		case "-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename":
			if i+1 < len(args) && strings.ContainsAny(args[i+1], "*?[") && hit == "" {
				hit = args[i] + " " + args[i+1]
			}
		case "-maxdepth":
			if i+1 < len(args) {
				depth = atoi(args[i+1])
			}
		case "-regex", "-iregex":
			if i+1 < len(args) && hit == "" {
				hit = args[i] + " " + args[i+1]
			}
		}
	}
	return dirs, hit, depth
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
	"-d": true, "--max-depth": true, "--min-depth": true, "--exact-depth": true,
	"-t": true, "--type": true, "-e": true, "--extension": true,
	"-E": true, "--exclude": true, "-S": true, "--size": true, "-c": true, "--color": true,
	"-j": true, "--threads": true, "-o": true, "--owner": true,
	"--changed-within": true, "--changed-before": true, "--base-directory": true,
	"--path-separator": true, "--ignore-file": true, "--and": true, "--max-results": true,
	"--format": true,
}

// fdOperands returns fd's search paths and its pattern when it has one.
func fdOperands(args []string) (dirs []string, hit string, depth int) {
	var pos []string
	depth = -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "-d" || a == "--max-depth") && i+1 < len(args):
			depth = atoi(args[i+1])
			i++
		case a == "-x" || a == "--exec" || a == "-X" || a == "--exec-batch":
			i = len(args)
		case a == "--search-path" && i+1 < len(args):
			dirs = append(dirs, args[i+1])
			i++
		case a == "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "-"):
			if fdValued[a] {
				i++
			}
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 {
		return nil, "", depth
	}
	return append(dirs, pos[1:]...), pos[0], depth
}

// expand makes tok an absolute, cleaned path, resolving a leading ~, $HOME or
// ${HOME}. It reports false for anything that is not a path of that shape.
func expand(tok, home string) (string, bool) {
	switch {
	case tok == "~" || tok == "$HOME" || tok == "${HOME}":
		return home, true
	case strings.HasPrefix(tok, "~/"):
		return path.Join(home, tok[2:]), true
	case strings.HasPrefix(tok, "$HOME/"):
		return path.Join(home, tok[6:]), true
	case strings.HasPrefix(tok, "${HOME}/"):
		return path.Join(home, tok[8:]), true
	case strings.HasPrefix(tok, "/"):
		return path.Clean(tok), true
	}
	return "", false
}

func segments(cmd string) []string {
	f := func(r rune) bool { return r == ';' || r == '&' || r == '|' || r == '\n' }
	return strings.FieldsFunc(cmd, f)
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
