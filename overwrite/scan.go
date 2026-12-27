package overwrite

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-gitsafe/gitsafe/discard"
	"github.com/go-gitsafe/gitsafe/shellcmd"
)

// word is what the shell makes of one word; "" when that cannot be told without
// running something.
type word string

// group is where the scan stands in one list of commands: the whole text, or
// what is between ( ), { }, $( ), if and fi, do and done.
type group struct {
	closer string // what ends it
	dir    string // where the next command runs; "" when it cannot be told
	fed    bool   // its stdin carries a version from git
	arg    bool   // it is a $( ): what it writes becomes words
	shows  bool   // a command in it has written one

	// the stage of a pipeline being read
	piped      bool   // it reads the stage before
	in         bool   // its stdin carries a version from git
	out        bool   // a group in it writes one
	from       string // dir where it started
	start, end int    // its text; start is -1 until it has one
	escaped    bool
	words      []word
	targets    []word // files its redirections truncate
	redir      byte   // the redirection waiting for its word: '>', '&' for >&, '<' for one that truncates nothing

	// the word being read
	open   bool
	at     int
	text   []byte
	lost   bool // it cannot be told
	single bool // between single quotes
}

func newGroup(closer, dir string, fed bool) group {
	return group{closer: closer, dir: dir, fed: fed, in: fed, from: dir, start: -1}
}

// scanner reads a command from left to right, once. It holds the groups that
// are open in a slice, so a hostile text costs memory, not stack.
type scanner struct {
	group
	outer   []group
	parens  int // groups in outer or open that a ) ends
	src     string
	class   []byte
	home    string
	unsaved func(string) (bool, error)
	found   Finding
}

func check(cmd, cwd, home string, unsaved func(string) (bool, error)) Finding {
	s := scanner{group: newGroup("", cwd, false), src: cmd, class: shellcmd.Classify(cmd), home: home, unsaved: unsaved}
	for i := 0; i < len(cmd) && !s.found.Found(); {
		i = s.step(i)
	}
	s.endStage(len(cmd), ';')
	return s.found
}

// peek is the byte at i, or 0 past the end.
func (s *scanner) peek(i int) byte {
	if i < len(s.src) {
		return s.src[i]
	}
	return 0
}

// step reads what stands at i and returns where to go on.
func (s *scanner) step(i int) int {
	c := s.src[i]
	switch s.class[i] {
	case shellcmd.ClassComment, shellcmd.ClassHeredocQuoted, shellcmd.ClassHeredocExpanded:
		s.endWord(i)
		return i + 1
	case shellcmd.ClassSingle:
		s.begin(i)
		switch {
		case c == '\'':
			s.single = !s.single
		case c == '$' && !s.single: // $'…' has escapes of its own
			s.lost = true
		default:
			s.text = append(s.text, c)
		}
		return i + 1
	case shellcmd.ClassDouble:
		s.begin(i)
		return s.quoted(i)
	}
	return s.code(i)
}

// begin opens a word at i unless one is open.
func (s *scanner) begin(i int) {
	if !s.open {
		s.open, s.at = true, i
	}
}

func (s *scanner) quoted(i int) int {
	switch c := s.src[i]; c {
	case '"':
	case '`':
		s.lost = true
	case '$':
		return s.dollar(i)
	case '\\': // only some are removed between double quotes
		next := s.peek(i + 1)
		if strings.IndexByte("$`\"\\\n", next) < 0 {
			s.text = append(s.text, c)
		}
		if next != '\n' {
			s.text = append(s.text, next)
		}
		return i + 2
	default:
		s.text = append(s.text, c)
	}
	return i + 1
}

func (s *scanner) code(i int) int {
	c, next := s.src[i], s.peek(i+1)
	switch c {
	case ' ', '\t':
		s.endWord(i)
	case '\n', ';':
		s.endStage(i, c)
	case '|':
		if next == '|' {
			s.endStage(i, ';')
			return i + 2
		}
		s.endStage(i, '|')
		if next == '&' {
			return i + 2
		}
	case '&':
		switch next {
		case '&':
			s.endStage(i, ';')
			return i + 2
		case '>': // &> is > for both outputs
			s.endWord(i)
		default:
			s.endStage(i, '&')
		}
	case '<', '>':
		return s.redirection(i)
	case '(':
		s.endWord(i)
		s.touch(i, i+1)
		s.redir = 0
		if next == ')' { // the name of a function
			s.words = nil
		}
		s.push(")", s.in)
	case ')':
		s.closeParen(i)
	case '$':
		s.begin(i)
		return s.dollar(i)
	case '\\':
		if next == '\n' { // the line goes on
			return i + 2
		}
		s.begin(i)
		if i+1 < len(s.src) {
			s.text = append(s.text, next)
		}
		return i + 2
	default:
		s.begin(i)
		if strings.IndexByte("`'\"", c) >= 0 { // a quote here closes nothing
			s.lost = true
		}
		if c == '~' && s.at == i {
			s.tilde(next)
		} else {
			s.text = append(s.text, c)
		}
	}
	return i + 1
}

// tilde reads a ~ that starts a word: the home directory, or another user's.
func (s *scanner) tilde(next byte) {
	if s.home == "" || strings.IndexByte("/ \t\n;&|<>()\x00", next) < 0 {
		s.lost = true
	}
	s.text = append(s.text, s.home...)
}

// dollar reads an expansion: $HOME and $PWD are known, and the commands of a
// $( ) are read in their turn.
func (s *scanner) dollar(i int) int {
	end := i + 1
	switch s.peek(end) {
	case '(':
		s.lost = true
		s.push(")", false)
		s.arg = true
		return end + 1
	case '{':
		for depth := 1; depth > 0 && end+1 < len(s.src); {
			end++
			switch {
			case s.src[end] == '}':
				depth--
			case s.src[end] == '{' && s.src[end-1] == '$':
				depth++
			}
		}
		end++
	default:
		for end < len(s.src) && isName(s.src[end]) {
			end++
		}
	}
	value := ""
	switch s.src[i:end] {
	case "$HOME", "${HOME}":
		value = s.home
	case "$PWD", "${PWD}":
		value = s.dir
	}
	if value == "" {
		s.lost = true
	}
	s.text = append(s.text, value...)
	return end
}

func isName(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// redirection reads the operator at i.
func (s *scanner) redirection(i int) int {
	if s.peek(i+1) == '(' { // <( ) and >( ) are words that run commands
		s.begin(i)
		s.lost = true
		s.push(")", false)
		return i + 2
	}
	if len(s.words) > 0 && s.words[0] == "[[" && !slices.Contains(s.words, "]]") {
		s.endWord(i)
		if !slices.Contains(s.words, "]]") { // inside [[ ]] it compares
			return i + 1
		}
	}
	if s.open && s.redir == 0 && strings.Trim(s.src[s.at:i], "0123456789") == "" { // 2>
		s.touch(s.at, i)
		s.forget()
	}
	s.endWord(i)
	end := i + 1
	s.redir = s.src[i]
	if s.redir == '>' {
		switch s.peek(end) {
		case '>':
			s.redir = '<'
			end++
		case '&':
			s.redir = '&'
			end++
		}
		if c := s.peek(end); c == '|' || c == '!' { // whatever noclobber says
			end++
		}
	} else {
		for strings.IndexByte("<>&-", s.peek(end)) >= 0 {
			end++
		}
	}
	s.touch(i, end)
	return end
}

// touch makes the text of the stage hold from and to.
func (s *scanner) touch(from, to int) {
	if s.start < 0 {
		s.start = from
	}
	s.end = to
}

// forget drops the word being read.
func (s *scanner) forget() {
	s.open, s.text, s.lost, s.single = false, nil, false, false
}

// endWord ends the word being read, if any, before i.
func (s *scanner) endWord(i int) {
	if !s.open {
		return
	}
	raw, w := s.src[s.at:i], word(s.text)
	if s.lost {
		w = ""
	}
	s.forget()
	switch s.redir {
	case 0:
		s.argument(raw, w, i)
		return
	case '>':
		s.targets = append(s.targets, w)
	case '&': // >&file writes a file, >&2 and >&- do not
		if strings.Trim(string(w), "0123456789-") != "" {
			s.targets = append(s.targets, w)
		}
	}
	s.redir = 0
	s.touch(s.at, i)
}

// closers maps a word that opens a group to the one that ends it.
var closers = map[string]string{
	"{": "}", "if": "fi", "case": "esac",
	"for": "done", "while": "done", "until": "done", "select": "done",
}

// between are the words that stand in front of a command.
var between = map[string]bool{"then": true, "else": true, "elif": true, "do": true, "!": true, "time": true}

// argument takes a word that no redirection waits for. raw is how it is spelled.
func (s *scanner) argument(raw string, w word, end int) {
	first := len(s.words) == 0
	name, value, assigns := strings.Cut(raw, "=")
	switch {
	case raw == s.closer && (first || raw == "}"): // zsh ends { a } without a ;
		s.pop(end)
	case first && between[raw]:
	case first && closers[raw] != "":
		s.touch(s.at, end)
		s.push(closers[raw], s.in)
	case first && assigns && isIdentifier(name):
		s.touch(s.at, end)
		if name == discard.Escape {
			s.escaped = strings.Trim(value, `"'`) != "" && string(w) != "" && string(w) != name+"=0"
		}
	default:
		s.touch(s.at, end)
		s.words = append(s.words, w)
	}
}

func isIdentifier(name string) bool {
	for i := 0; i < len(name); i++ {
		if !isName(name[i]) {
			return false
		}
	}
	return name != ""
}

// push opens a group inside the stage being read.
func (s *scanner) push(closer string, fed bool) {
	s.outer = append(s.outer, s.group)
	if closer == ")" {
		s.parens++
	}
	s.group = newGroup(closer, s.dir, fed)
}

// pop ends the innermost group, whose closing word ends before end.
func (s *scanner) pop(end int) {
	s.endStage(end, ';')
	in := s.group
	s.group = s.outer[len(s.outer)-1]
	s.outer = s.outer[:len(s.outer)-1]
	if in.shows && (!in.arg || printsWords(s.words)) {
		s.out = true
	}
	if in.closer == ")" {
		s.parens--
	} else {
		s.dir = in.dir // no other shell ran it
	}
	s.end = end
}

// printsWords reports whether a command writes its own arguments.
func printsWords(words []word) bool {
	return len(words) > 0 && (words[0] == "echo" || words[0] == "printf")
}

func (s *scanner) closeParen(i int) {
	s.endStage(i, ';')
	if s.closer == "esac" || s.parens == 0 { // the end of a pattern
		return
	}
	for s.closer != ")" { // zsh has short forms that no word ends
		s.pop(i)
	}
	s.pop(i + 1)
	if s.closer == "esac" && !s.open {
		s.words = nil // a command starts after the pattern `(x)`
	}
}

// endStage judges the stage that ends before i, at an operator: '|' passes its
// output on, and no `cd` in it outlives a '|' or a '&'.
func (s *scanner) endStage(i int, op byte) {
	s.endWord(i)
	if op == '\n' && s.start < 0 {
		return // an empty line, or the one after a |
	}
	shows := s.out || !s.escaped && isShow(s.words)
	if s.in || shows {
		s.judge(s.targets)
	}
	if len(s.words) > 0 {
		switch first := string(s.words[0]); {
		case first == "cd":
			s.cd(s.words[1:])
		case filepath.Base(first) == "tee":
			if s.in {
				s.judge(teeFiles(s.words[1:]))
			}
		}
	}
	if s.piped || op != ';' && op != '\n' {
		s.dir = s.from
	}
	next := newGroup(s.closer, s.dir, s.fed)
	next.arg, next.shows = s.arg, s.shows || shows
	if op == '|' {
		next.piped, next.in = true, s.in || shows
	}
	s.group = next
}

// cd follows a change of directory.
func (s *scanner) cd(args []word) {
	for len(args) > 0 && (args[0] == "-P" || args[0] == "-L" || args[0] == "--") {
		args = args[1:]
	}
	switch {
	case len(args) == 0:
		s.dir = s.home
	case args[0] == "-":
		s.dir = ""
	default:
		s.dir = s.resolve(args[0])
	}
}

// teeFiles is what tee empties: nothing when it appends.
func teeFiles(args []word) []word {
	var files []word
	flags := true
	for _, a := range args {
		p := string(a)
		switch {
		case flags && p == "--":
			flags = false
		case flags && (p == "--append" || strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "--") && strings.Contains(p, "a")):
			return nil
		case flags && strings.HasPrefix(p, "-"):
		default:
			files = append(files, a)
		}
	}
	return files
}

// judge refuses the stage when a file it empties holds work git does not have.
func (s *scanner) judge(files []word) {
	for _, name := range files {
		path := s.resolve(name)
		if path == "" || s.found.Found() {
			continue
		}
		lost, err := s.unsaved(path)
		switch {
		case err != nil:
			s.found = Finding{
				Match: s.src[s.start:s.end],
				Why:   fmt.Sprintf("this writes a version from git over %s, and whether that file holds uncommitted work could not be read (%v).", name, err),
			}
		case lost:
			s.found = Finding{
				Match: s.src[s.start:s.end],
				Why:   fmt.Sprintf("this writes a version from git over %s, which has changes that are neither staged nor committed: they would be gone, with no reflog to find them in.", name),
			}
		}
	}
}

// resolve makes p absolute, or "" when p or the directory is not known.
func (s *scanner) resolve(p word) string {
	switch {
	case p == "":
		return ""
	case filepath.IsAbs(string(p)):
		return filepath.Clean(string(p))
	case s.dir == "":
		return ""
	}
	return filepath.Join(s.dir, string(p))
}

// runners start the command their arguments spell.
var runners = map[string]bool{
	"command": true, "env": true, "exec": true, "nice": true, "nohup": true,
	"noglob": true, "timeout": true, "brief": true, "rtk": true,
}

// isShow reports whether words run git show or git cat-file.
func isShow(words []word) bool {
	for i, w := range words {
		name := filepath.Base(string(w))
		if name == "git" {
			sub := subcommand(words[i+1:])
			return sub == "show" || sub == "cat-file"
		}
		if i == 0 && !runners[name] {
			return false
		}
	}
	return false
}

// subcommand skips git's own options.
func subcommand(args []word) word {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace":
			i++ // its value
		case !strings.HasPrefix(string(a), "-"):
			return a
		}
	}
	return ""
}
