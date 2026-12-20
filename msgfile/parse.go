package msgfile

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	b := &budget{deadline: time.Now().Add(MaxTime), seen: map[seenKey]struct{}{}}
	return check(cmd, cwd, home, b, 0)
}

// check is Check with its bounds; depth is how deep a nested command is.
func check(cmd, cwd, home string, b *budget, depth int) Finding {
	parsed := 0
	// ⛔ THE choke point: every text the parser reads (the command, and each eval,
	// trap, `sh -c`, here-document, here-string, `env -S`, `fish -C` text, which the
	// walk builds and may GROW by substituting a directory of up to MaxPath bytes)
	// passes here, so the size cap holds per text, not only for the outer command.
	if len(cmd) > MaxCommand {
		return refuse("", "a command over "+strconv.Itoa(MaxCommand)+" bytes that may name a message file or run a shell (this counts each nested text, grown by $PWD, too) is not read here; split it or put the long text in a file", "")
	}
	// ⛔ The parser recurses one level per opener, and its goroutine stack is outside
	// every budget: 8 KiB of `(` cost 104 MiB resident. The depth is counted on the
	// text, before the parser sees it, and a deeper text is refused.
	if openers(cmd) > MaxNest {
		return refuse(cmd, "a text with more than "+strconv.Itoa(MaxNest)+" groupings ( [ { is not read here; flatten it", "")
	}
	// the parser's tree is memory too, and the tree of a script lives while the
	// scripts nested in it are read: it is charged before it is built.
	// and each reading allocates a parser (about 12 KiB measured) whatever the
	// text: thousands of short nested scripts are charged for it.
	// a `$` is the costliest node (a parameter expansion with its parts, 0.9 to
	// 1.5 KiB per reading measured), so each is charged on top of the text.
	// a `$` inside single quotes is text, not an expansion, and is not charged.
	// MaxCommand bounds every text read here, so one text costs at most that; this
	// refusal bounds the SUM over the nested texts of one command.
	if b.mem += TreeFactor*len(cmd) + ParseCost*len(variants) + ExpansionCost*expansions(cmd); b.mem > MaxMemory {
		return refuse(cmd, "the command makes this check build more than "+strconv.Itoa(MaxMemory)+" bytes of text and syntax tree (nested scripts, $PWD copies, long words); split it", "")
	}
	start := *b
	most := start
	for _, v := range variants {
		f, err := syntax.NewParser(syntax.Variant(v)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			continue
		}
		parsed++
		// the readings are one command, so the files they resolve are counted once
		// (the larger), but the memory each builds is CUMULATIVE: each variant's walk
		// used to restart from the same start, so work doubled per nested level.
		vb := start
		vb.mem = most.mem
		w := &walker{home: home, b: &vb, depth: depth, dir: cwd} //budgetgate:ok vb copies the one budget and the readings fold back: a fixed few variants
		fd := w.run(f)
		for i := 0; !fd.Found() && i < len(w.pending); i++ {
			n := w.pending[i]
			fd = check(n.text, n.dir, home, &vb, n.depth)
		}
		if !fd.Found() && w.late.Found() {
			fd = w.late
		}
		if fd.Found() {
			return fd
		}
		most.resolves = max(most.resolves, vb.resolves)
		most.bytes = max(most.bytes, vb.bytes)
		most.mem = vb.mem
	}
	b.resolves, b.bytes, b.mem = most.resolves, most.bytes, most.mem
	if parsed == 0 {
		return refuse(cmd, "the command is not shell this check can read, so it cannot tell whether it names a message file in the scratchpad root; rewrite it plainly", "")
	}
	return Finding{}
}

// plainParam spells x when it is exactly $HOME, ${HOME}, $PWD or ${PWD} and is
// "" for any other expansion: it reads the node, so its cost does not depend on
// how deeply the expansion nests.
func plainParam(x *syntax.ParamExp) string {
	if x.Param == nil || x.Flags != nil || x.Excl || x.Length || x.Width || x.IsSet ||
		x.Split != syntax.OptUnset || x.GlobSubst != syntax.OptUnset || x.RcExpand != syntax.OptUnset ||
		x.NestedParam != nil || x.Index != nil || len(x.Subscripts) != 0 || len(x.Modifiers) != 0 ||
		x.Slice != nil || x.Repl != nil || x.Names != 0 || x.Exp != nil {
		return ""
	}
	switch x.Param.Value {
	case "HOME", "PWD":
		if x.Short {
			return "$" + x.Param.Value
		}
		return "${" + x.Param.Value + "}"
	}
	return ""
}

// walker follows the commands of one parsed script in the order they run.
type walker struct {
	home  string
	b     *budget
	depth int // how deep the script itself is nested (eval, sh -c, $( ))
	nest  int // substitutions open at this point of the tree
	// nontop counts the subshells and function bodies open at this point: a
	// reader there is not at the top level of the line.
	nontop int
	// outer is the words the here-strings and here-documents of the compound
	// commands open at this point give to an xargs inside them.
	outer  []string
	dir    string
	pushed []string // the directories pushd left, for popd
	stack  []scope
	found  Finding
	// pending holds the nested texts the walk met: they are read AFTER this
	// text's Walk returned (see check), so the parser stacks of the nesting levels
	// never add up: one level's recursion is over when the next one's begins.
	pending []nested
	// late is a refusal about the command as a whole (a shell that also reads its
	// script from stdin): it stands only if no nested text is refused first, so the
	// reason a caller reads names the bound that refused, not this one.
	late Finding
}

// nested is a text to read, in the directory and at the depth it runs at.
type nested struct {
	text, dir string
	depth     int
}

// scope is what Walk's closing call must undo: a subshell, `$( )` or `<( )`
// gives the directory back, and a substitution is one level deeper.
type scope struct {
	dir   string
	reset bool
	sub   bool
	nt    bool
	fed   bool     // a compound command with a here-string or a here-document:
	outer []string // the words the commands around it are given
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
			if s.nt {
				w.nontop--
			}
			if s.fed {
				w.outer = s.outer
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
			switch c := x.Cmd.(type) {
			case *syntax.CallExpr:
				w.settings(c.Assigns)
				if !w.found.Found() {
					w.call(c, x.Redirs)
				}
			case *syntax.DeclClause: // export GIT_CONFIG_KEY_0=alias.c
				w.settings(c.Args)
			default:
				// { xargs git commit; } <<< "-F M": every command inside may read it.
				if fed := w.fed(x.Redirs); len(fed) > 0 && w.charge(16*(len(w.outer)+len(fed))) {
					s = scope{outer: w.outer, fed: true}
					w.outer = append(w.outer[:len(w.outer):len(w.outer)], fed...)
				}
			}
		case *syntax.Subshell:
			s = scope{dir: w.dir, reset: true, nt: true}
			w.nontop++
		case *syntax.FuncDecl:
			s = scope{nt: true}
			w.nontop++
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

// fold lower-cases a command name the way a volume that ignores case compares
// it: through upper case, so the long s of "ſh" is the s of "sh" (APFS folds
// it, strings.ToLower does not).
// The sharp s and the Latin ligatures U+FB00 to U+FB06 are spelled out too: the
// volume folds them to their letters and Go's case mapping does not.
func fold(name string) string {
	return strings.ToLower(strings.ToUpper(ligatures.Replace(name)))
}

// toolName is the folded base name of a command word. ⛔ A name over MaxName bytes
// is REFUSED, not passed on unfolded: folding it allocated several copies the
// budget never charged, and a volume may take a longer name than MaxName bytes
// (APFS counts 255 UTF-16 units: 765 bytes of three-byte letters), so "no tool
// has one" is the table's property, not the file system's. No tool has such a
// name, so the refusal costs nothing and rests on no table.
func (w *walker) toolName(word string) (string, bool) {
	base := filepath.Base(word)
	if len(base) > MaxName {
		w.found = refuse("", "a command name over "+strconv.Itoa(MaxName)+" bytes is not read here; no tool has one", "")
		return "", false
	}
	return fold(strings.TrimPrefix(base, "=")), true // zsh's =git is the path of git
}

var ligatures = strings.NewReplacer("ß", "ss", "ẞ", "ss", "ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st")

// isShell reports whether name is a shell that runs a script it is given with
// -c, on a here-document or on a here-string.
func isShell(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "dash", "ksh", "csh", "tcsh", "fish",
		"rbash", "rzsh", "ash", "mksh", "pdksh", "oksh", "yash", "posh", "pwsh":
		return true
	}
	return false
}

// seenKey names a nested text read clean; comparing it allocates nothing.
type seenKey struct {
	depth     int
	dir, text string
}

// script checks the text of eval, `sh -c` or a shell's input, which runs in dir.
func (w *walker) script(text, dir string) {
	if !w.charge(len(text)) {
		return
	}
	if w.depth+w.nest >= MaxDepth {
		w.found = refuse(text, "commands nested more than "+strconv.Itoa(MaxDepth)+" deep are not read here; flatten it", "")
		return
	}
	// a nested text read clean once, in the same directory and at the same depth,
	// reads clean again: the second dialect (and a repeated text) do not re-read it.
	// ⛔ Without this each level was read once per dialect of the level above: 2^depth.
	// ⛔ A struct key: a concatenated string allocated len(dir)+len(text) on every call, a
	// hit included, and the directory (up to MaxPath) was charged nowhere.
	key := seenKey{depth: w.depth + w.nest, dir: dir, text: text}
	if _, ok := w.b.seen[key]; ok {
		return
	}
	// queued, not read here: this runs inside the ancestor's Walk, whose parser
	// stack is still held. A refusal found later refuses the whole command, so the
	// text is recorded as seen now.
	w.pending = append(w.pending, nested{text, dir, w.depth + w.nest + 1})
	if w.b.seen != nil && len(w.b.seen) < MaxSeen {
		w.b.seen[key] = struct{}{}
	}
}

// expansions counts the `$` of cmd that can be an expansion: those outside a
// single-quoted span (a quote that never closes is the parser's error, not ours).
func expansions(cmd string) int {
	n := 0
	dq := false
	for i := 0; i < len(cmd); i++ {
		switch cmd[i] {
		case '\\':
			i++
		case '"':
			dq = !dq
		case '$':
			n++
		case '\'':
			if dq {
				continue
			}
			if j := strings.IndexByte(cmd[i+1:], '\''); j >= 0 {
				i += j + 1
			}
		}
	}
	return n
}

// wi is what the syntax of one word says: lit when it is plain text with no
// quote, escape, expansion, glob, brace or tilde in it; fuzzy when it is
// unquoted and can become several words or other words than it reads (an
// expansion, a glob, a brace list); quoted when the whole word is one quoted
// string of plain characters, which every shell reads as written (see
// quotedPlain).
type wi struct{ lit, fuzzy, quoted bool }

// litChars are the characters a literal word does not hold.
const litChars = "\\*?[]{}~$`'\"!<>|&;() \t\n"

// quotedPlain reports whether a word is ONE quoted string, quotes at both ends,
// that holds no character a shell could read otherwise: litChars less the
// blank, which is why a path gets quoted at all ("Application Support"). A word
// quoted in part, and $'...' or $"...", are not.
func quotedPlain(a *syntax.Word) bool {
	if len(a.Parts) != 1 {
		return false
	}
	text := ""
	switch x := a.Parts[0].(type) {
	case *syntax.SglQuoted:
		if x.Dollar {
			return false
		}
		text = x.Value
	case *syntax.DblQuoted:
		if x.Dollar || len(x.Parts) != 1 {
			return false
		}
		l, ok := x.Parts[0].(*syntax.Lit)
		if !ok {
			return false
		}
		text = l.Value
	}
	return text != "" && !strings.ContainsAny(strings.ReplaceAll(text, " ", ""), litChars)
}

func wordInfo(a *syntax.Word) wi {
	r := wi{lit: len(a.Parts) > 0, quoted: quotedPlain(a)}
	for _, p := range a.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(x.Value, litChars) {
				r.lit = false
			}
			if strings.ContainsAny(x.Value, "{*?[") {
				r.fuzzy = true
			}
		case *syntax.SglQuoted, *syntax.DblQuoted:
			r.lit = false
		default:
			r.lit, r.fuzzy = false, true
		}
	}
	return r
}

// notTopWhy is the reason given when a reader token is not at the top level.
const notTopWhy = "a message reader (git commit/tag/notes/merge..., git-commit, ghpr, ghissue, ghrel, ghrelease, ghadvisory, orgedit, ghrepo) with a file option appears here behind a wrapper, in a shell string, a function, a subshell or an alias: this check reads a reader only as a top-level simple command and does not reconstruct what the rest runs, so it is refused; run the reader directly with a literal absolute path outside the scratchpad root"

// canRead reports whether the reader name, given args, can be asked to read a
// message file.
func canRead(name string, args []string) bool {
	switch {
	case ghTools[name] != nil:
		return anyWord(args, toolFileOption)
	case dashedReaders[name]:
		return anyWord(args, fileOption) // the subcommand is in the name
	}
	return commitLater(args)
}

// aliasWhy is the reason given for an alias defined through git's environment.
const aliasWhy = "a git alias can run any command, so this check cannot tell what a command with one reads; do not define an alias through GIT_CONFIG_KEY_n or GIT_CONFIG_PARAMETERS"

// configAlias reports whether setting, a NAME=value word, gives git a
// configuration through its environment that can define an alias.
func configAlias(setting string) bool {
	switch name, _, _ := strings.Cut(setting, "="); name {
	case "GIT_CONFIG", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM":
		return false // the path of a file: "alias." in it defines nothing
	}
	return strings.HasPrefix(setting, "GIT_CONFIG") && definesAlias(setting)
}

// settings refuses an assignment that defines a git alias.
func (w *walker) settings(as []*syntax.Assign) {
	for _, a := range as {
		if a.Value == nil {
			continue
		}
		name := ""
		if a.Name != nil {
			name = a.Name.Value + "="
		}
		if configAlias(name + w.word(a.Value, false)) {
			w.found = refuse(strings.TrimSuffix(name, "="), aliasWhy, "")
			return
		}
	}
}

// fed is the words a here-string or a here-document gives a command: xargs adds
// them to the command it runs. The words are charged before the text is split.
func (w *walker) fed(redirs []*syntax.Redirect) []string {
	var out []string
	for _, r := range redirs {
		var text string
		switch {
		case r.Hdoc != nil:
			text = w.word(r.Hdoc, true)
		case r.Word != nil && r.Op == syntax.WordHdoc:
			text = w.word(r.Word, false)
		}
		if !w.charge(FedCost * blanks(text)) {
			return nil
		}
		out = append(out, strings.Fields(text)...)
	}
	return out
}

// FedCost is what one word of a here-string or a here-document costs of the
// memory budget: its place in the slice it is split into, in the list of its
// command and in the list of the commands around it.
const FedCost = 48

// given is the words xargs reads for a command with redirs: its own, then those
// of the commands around it, which are charged again for every command that
// copies them.
func (w *walker) given(redirs []*syntax.Redirect) []string {
	own := w.fed(redirs)
	if !w.charge(FedCost * len(w.outer)) {
		return nil
	}
	return append(own, w.outer...)
}

// joined is words as one text, charged before it is built; it is empty, and the
// command refused, when the budget does not hold it.
func (w *walker) joined(words []string) string {
	n := 0
	for _, x := range words {
		n += len(x) + 1
	}
	if !w.charge(n) {
		return ""
	}
	return strings.Join(words, " ")
}

// blanks counts the blanks of s: one less than its words, at least.
func blanks(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// call checks one simple command.
func (w *walker) call(c *syntax.CallExpr, redirs []*syntax.Redirect) {
	words := make([]string, 0, len(c.Args))
	for _, a := range c.Args {
		words = append(words, w.word(a, false))
	}
	infos := make([]wi, len(c.Args))
	for i, a := range c.Args {
		infos[i] = wordInfo(a)
	}
	d := w.dir
	orig := words
	var name string // the name of words[0], whichever way the loop ends
	xargs := false  // the command also gets the words xargs reads
	for len(words) > 0 {
		// a refused name (w.found is set) comes back as "": no wrapper, shell or
		// reader is named "", so the rest of the call reads nothing and replaces
		// no finding (TestLongCommandNameIsRefused holds that, words after it too).
		name, _ = w.toolName(words[0])
		name = gnuName(name)
		if name == "env" {
			if text, rest, ok := envSplit(words[1:]); ok {
				// env -S 'words': the string is split into the command to run.
				// the string may start with env's own options, so it is read as
				// env's arguments again, not as a command named after one.
				full := append([]string{"env", text}, rest...)
				if xargs {
					full = append(full, w.given(redirs)...)
				}
				w.script(w.joined(full), d)
				return
			}
			if p := envChdir(words[1:]); p != "" {
				if q, ok := w.dirOf("env", p, d); ok {
					d = absolute(d, q) // dirOf has bounded it
				}
			}
		}
		rest, ok := unwrap(name, words[1:])
		if !ok {
			break
		}
		xargs = xargs || name == "xargs"
		words = rest
	}
	// more is the words xargs reads, where shown, and line is orig with them.
	var more []string
	if xargs {
		more = w.given(redirs)
	}
	line := append(orig[:len(orig):len(orig)], more...)
	if w.found.Found() || !w.chargeWords(line) {
		return
	}
	if len(words) == 0 {
		// `xargs env <<< 'git commit -F M'`: the command itself is among them.
		switch {
		case !xargs:
		case elsewhere(line, false):
			w.found = refuse(orig[0], notTopWhy, "")
		case anyWord(line, configAlias):
			w.found = refuse(orig[0], aliasWhy, "")
		}
		return
	}
	args := words[1:]
	wrapped := len(orig) != len(words)
	// env GIT_CONFIG_KEY_0=alias.c ...: a setting among the wrappers' words, or
	// among those of a command that may be a wrapper this check does not know.
	before := orig[:len(orig)-len(words)]
	if name != "git" && !inert[name] {
		before = line
	}
	if anyWord(before, configAlias) {
		w.found = refuse(orig[0], aliasWhy, "")
		return
	}
	given := append(args[:len(args):len(args)], more...)
	// ⛔ The allowlist. A reader is judged only as a top-level simple command:
	// not behind a wrapper, not in a shell string, function or subshell. A
	// reader token anywhere else on the line is refused (elsewhere), with no
	// attempt to reconstruct a path: a wrapper this check follows may be read
	// with the wrong arity, and one it does not know is not followed at all.
	lits := infos[len(orig)-len(words):]
	isReader := name == "git" || dashedReaders[name] || ghTools[name] != nil
	top := w.depth == 0 && w.nest == 0 && w.nontop == 0 && !wrapped
	switch {
	case isReader && !top:
		if canRead(name, given) {
			w.found = refuse(orig[0], notTopWhy, "")
			return
		}
	case !isReader && !inert[name] && elsewhere(line, name == "alias"):
		w.found = refuse(orig[0], notTopWhy, "")
		return
	case !isReader && !lits[0].lit && commitLater(given):
		// a command word that is a quote, an expansion or a glob may be git.
		w.found = refuse(orig[0], "a command word this check cannot read (a quote, an expansion or a glob) is given a git subcommand and a file option: it may be git, so it is refused; spell the command name plainly", "")
		return
	}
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
		if name == "fish" {
			// fish -C 'cmd' / --init-command=cmd / --command runs cmd as -c does.
			for i, x := range args {
				text, has := "", false
				switch {
				case x == "-C" || x == "--init-command" || x == "--command":
					if i+1 < len(args) {
						text, has = args[i+1], true
					}
				case strings.HasPrefix(x, "--init-command="):
					text, has = x[len("--init-command="):], true
				case strings.HasPrefix(x, "--command="):
					text, has = x[len("--command="):], true
				case strings.HasPrefix(x, "-C") && len(x) > 2 && x[1] == 'C':
					text, has = x[2:], true
				}
				if has {
					w.script(text, d)
				}
			}
		}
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
		}
		if !seen && sh.stdin && !w.found.Found() {
			w.late = refuse(name, "a shell reading its script from a pipe, a redirection or the terminal runs text this check cannot see, so it cannot tell whether it names a message file in the scratchpad root; pass the script with -c '...' or a heredoc, or run a script file", "")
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
			if p, ok := w.dirOf(name, a[0], d); ok {
				if name == "pushd" {
					w.pushed = append(w.pushed, w.dir)
				}
				w.dir = absolute(d, p)
			}
		}
		return
	}
	rinfo := lits[1:]
	if dashedReaders[name] {
		// the dashed form of git commit, git tag, ...: the same reader.
		name, args = "git", append([]string{name[len("git-"):]}, args...)
		rinfo = append([]wi{{lit: true}}, rinfo...)
	}
	// targets gives no path when it refuses, so a refusal of its own stands.
	for _, t := range targets(w, name, args, rinfo) {
		abs := t.path
		if abs == "-" {
			continue // stdin
		}
		if !t.lit || !filepath.IsAbs(abs) || filepath.Clean(abs) != abs {
			w.found = refuse(t.match, "a message file must be spelled as ONE literal, absolute, clean path (no escape, $VAR, ~, glob, relative path or glued redirection; quotes only around the whole path): this check does not reconstruct what a shell would make of anything else", abs)
			return
		}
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
//
// A shell's option shapes are many (a bash long option with one dash, an option
// name glued to its letter, a long option this table does not know with a value
// of its own), and an option this reading misjudges would hide the -c. So the
// words after the first operand are still read for a -c cluster, and when any
// option is of a shape the table does not know, every operand is taken as text
// to check, not the first alone: the string is among them, and a word that is
// not shell is refused.
func parseShell(a []string) shellRun {
	var r shellRun
	hasS, amb := false, false
	var operands []string
	for i := 0; i < len(a); i++ {
		x := a[i]
		first := len(operands) == 0
		switch {
		case x == "--":
			operands = append(operands, a[i+1:]...)
			i = len(a)
		case x == "-" && first:
			hasS = true
			operands = append(operands, a[i+1:]...)
			i = len(a)
		case (x == "--version" || x == "--help") && first:
			return shellRun{inert: true}
		case x == "--rcfile" || x == "--init-file" || x == "--emulate" ||
			x == "-rcfile" || x == "-init-file":
			i++ // the word is the option's value, not an operand
		case oneDashLong[x] || x == "-" || x == "+":
		case strings.HasPrefix(x, "--"):
			name, _, _ := strings.Cut(x, "=")
			if !longShell[name] {
				amb = true // a long option this table does not know may take a value
			}
		case len(x) > 1 && (x[0] == '-' || x[0] == '+'):
			if x[0] == '-' && strings.Contains(x, "c") {
				r.c = true
			}
			if x[0] == '-' && first && strings.Contains(x, "s") {
				hasS = true
			}
			if o := strings.IndexAny(x[1:], "oO"); o >= 0 {
				if o == len(x)-2 {
					i++ // -o, -O, -eo: the next word names an option
				} else {
					amb = true // -oname, -Oname: glued to its letter
				}
			}
		default:
			operands = append(operands, x)
		}
	}
	switch {
	case r.c:
		if len(operands) > 0 {
			r.text, r.located = operands[0], true
			if amb {
				r.text = strings.Join(operands, "\n")
			}
		}
	case hasS || len(operands) == 0:
		r.stdin = true
	}
	return r
}

// oneDashLong are the bash long options that take one dash and no value.
var oneDashLong = map[string]bool{
	"-posix": true, "-norc": true, "-noprofile": true, "-login": true, "-restricted": true,
	"-verbose": true, "-noediting": true, "-debugger": true, "-pretty-print": true,
	"-dump-strings": true, "-dump-po-strings": true,
}

// longShell are the long options of bash and zsh that take no value.
var longShell = map[string]bool{
	"--posix": true, "--norc": true, "--noprofile": true, "--login": true, "--restricted": true,
	"--verbose": true, "--noediting": true, "--debugger": true, "--pretty-print": true,
	"--dump-strings": true, "--dump-po-strings": true,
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
		case len(x) > 1 && x[0] == '-':
			switch l, g := valuedIn(x, "uCPaS"); {
			case l == 'S' && g != "":
				return g, a[i+1:], true
			case l == 'S':
				if i+1 < len(a) {
					return a[i+1], a[i+2:], true
				}
				return "", nil, true
			case l != 0 && g == "":
				i++
			}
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
		case len(x) > 1 && x[0] == '-':
			switch l, g := valuedIn(x, "uSPaC"); {
			case l == 'C' && g != "":
				dir = g
			case l == 'C':
				if i+1 < len(a) {
					dir = a[i+1]
				}
				i++
			case l != 0 && g == "":
				i++
			}
		case isAssign(x):
		default:
			return dir
		}
	}
	return dir
}

// valuedIn reads the short-option cluster x (`-iS`, `-Eu`, `-sx5`) of a wrapper
// whose options taking a value are the letters of valued: the first such letter
// takes the rest of the cluster as its value, or the next word when it ends the
// cluster. letter is 0 when the cluster has none; glued is that rest.
func valuedIn(x, valued string) (letter byte, glued string) {
	if len(x) < 2 || x[0] != '-' || x[1] == '-' {
		return 0, ""
	}
	for p := 1; p < len(x); p++ {
		if strings.IndexByte(valued, x[p]) >= 0 {
			return x[p], x[p+1:]
		}
	}
	return 0, ""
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
// resolved and, as a message file, is refused.
const unknown = "$_"

// word spells a word as the shell would pass it, with quotes and escapes
// removed. $HOME and ${HOME} stay as written (expand reads them), $PWD is the
// directory the shell is in, and any other expansion is unknown. raw is for a
// here-document body, whose backslashes are text.
func (w *walker) word(wd *syntax.Word, raw bool) string {
	var sb strings.Builder
	w.parts(&sb, wd.Parts, false, raw)
	if !w.charge(sb.Len()) {
		return ""
	}
	return sb.String()
}

// charge spends n bytes of the one memory budget; it refuses the command, and
// reports false, when the budget is spent. Every string the walk builds goes
// through here before it is built: a site that grows memory without charging it
// is the defect, not the budget.
func (w *walker) charge(n int) bool {
	w.b.mem = min(w.b.mem+n, MaxMemory+1) // spent is spent: more cannot wrap an int
	if w.b.mem > MaxMemory {
		if !w.found.Found() {
			w.found = refuse("", "the command makes this check build more than "+strconv.Itoa(MaxMemory)+" bytes of text ($PWD copies, long words, nested scripts); split it", "")
		}
		return false
	}
	return true
}

const (
	// WordCost is what judging one word costs of the memory budget, whatever its
	// length: its place in two slices and the headers of its copies.
	WordCost = 128
	// WordByteCost is what judging one byte of a word costs: the word is copied to
	// fold its name, to drop its quotes and escapes and to empty its expansions,
	// for each kind of file option.
	WordByteCost = 16
)

// chargeWords charges the words that elsewhere splits args into (on blanks, and
// on the marks of a brace list), and their bytes, before it does. One $PWD can be
// a thousand words, so the bytes alone do not bound them; and one word can be a
// whole path given to a hundred commands, so neither does their number. One brace
// list makes elsewhere read every word a second time, so all are charged twice.
func (w *walker) chargeWords(args []string) bool {
	readings := 1
	if anyWord(args, braceList) {
		readings = 2
	}
	ok := w.charge(0)
	for range readings {
		for _, a := range args {
			n := 1
			for _, r := range a {
				if unicode.IsSpace(r) || r == '{' || r == ',' || r == '}' {
					n++
				}
			}
			ok = w.charge(WordCost*n + WordByteCost*len(a))
		}
	}
	return ok
}

// dirOf expands a directory operand of cd, pushd or env -C within d and checks
// that the directory it leads to is within MaxPath and the memory budget. The
// refusal is in w.found when ok is false and the path was too long or too heavy.
func (w *walker) dirOf(name, operand, d string) (string, bool) {
	p, ok := expandIn(operand, w.home, d)
	if !ok {
		return "", false
	}
	if n := len(absolute(d, p)); n > MaxPath {
		w.found = refuse(name, "a directory whose path is over "+strconv.Itoa(MaxPath)+" bytes is not tracked here; use a shorter path", "")
		return "", false
	}
	if !w.charge(len(p) + len(d)) {
		return "", false
	}
	return p, true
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
			// the node is read, never printed: printing a nested expansion costs
			// the square of its depth.
			s := plainParam(x)
			switch s {
			case "$HOME", "${HOME}":
				sb.WriteString(s)
			case "$PWD", "${PWD}":
				if !w.charge(len(w.dir)) {
					return
				}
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
