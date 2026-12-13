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
// The root is read from $HOME, so a relative path from a cwd that is the root
// (`cd <root> && ls go-*`) is not seen: the rule reads the command's own text
// and does not track `cd`. Every doubt allows. There is NO escape: the two ways
// out in [Advice] are cheaper than the search.
package cloneroot

import (
	"path"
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
	for _, part := range segments(shellcmd.StripQuotedHeredocs(cmd)) {
		fields := strings.Fields(part)
		for _, tok := range fields {
			if f := globbedFirstSegment(tok, home, root); f.Found() {
				return f
			}
		}
		if f := searchedRoot(fields, home, root); f.Found() {
			return f
		}
	}
	return Finding{}
}

// globbedFirstSegment is shape (a).
func globbedFirstSegment(tok, home, root string) Finding {
	abs, ok := expand(strings.Trim(tok, `"'`), home)
	if !ok || !strings.HasPrefix(abs, root+"/") {
		return Finding{}
	}
	rest := abs[len(root)+1:]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	if !strings.ContainsAny(rest, "*?[") {
		return Finding{}
	}
	return Finding{"glob", tok, "a glob in the first path segment below the clone root lists thousands of clones other sessions are working in, and the listing is truncated"}
}

// searchedRoot is shape (b).
func searchedRoot(fields []string, home, root string) Finding {
	i := commandIndex(fields)
	if i < 0 {
		return Finding{}
	}
	name := path.Base(fields[i])
	args := fields[i+1:]
	var dirs []string
	var hit string
	switch name {
	case "find":
		dirs, hit = findOperands(args)
	case "fd", "fdfind":
		dirs, hit = fdOperands(args)
	}
	if hit == "" {
		return Finding{}
	}
	for _, d := range dirs {
		abs, ok := expand(strings.Trim(d, `"'`), home)
		if ok && (abs == root || abs == "/" || strings.HasPrefix(root, abs+"/")) {
			return Finding{"search", name + " " + d + " … " + hit, name + " searches the clone root (or a directory above it) by pattern, which lists clones other sessions are working in"}
		}
	}
	return Finding{}
}

// wrappers may precede the command they run.
var wrappers = map[string]bool{"exec": true, "command": true, "sudo": true, "time": true, "nice": true, "env": true, "nohup": true, "--": true}

// commandIndex is the position of a find or fd command word: the first word,
// or one that follows `--` or a wrapper. -1 when there is none.
func commandIndex(fields []string) int {
	for i, f := range fields {
		switch path.Base(f) {
		case "find", "fd", "fdfind":
			if allAssignments(fields[:i]) || wrappers[fields[i-1]] || wrappers[path.Base(fields[i-1])] {
				return i
			}
		}
	}
	return -1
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

// findOperands returns find's directory operands and the first pattern
// operand that makes it a search ("" when none).
func findOperands(args []string) (dirs []string, hit string) {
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
		case "-regex", "-iregex":
			if i+1 < len(args) && hit == "" {
				hit = args[i] + " " + args[i+1]
			}
		}
	}
	return dirs, hit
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
func fdOperands(args []string) (dirs []string, hit string) {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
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
		return nil, ""
	}
	return append(dirs, pos[1:]...), pos[0]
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
