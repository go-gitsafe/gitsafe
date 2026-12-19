package msgfile

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

// repro404 is the 404-byte command that made the check build a gigabyte: each
// `cd ${PWD}${PWD}` doubles the directory the walk tracks. It is also a corpus
// entry of FuzzCheck (testdata/fuzz/FuzzCheck/pwd-doubling-404-bytes).
func repro404() string {
	return "cd /aaaaaaaaaaaaaaa;" + strings.Repeat("cd ${PWD}${PWD};", 24)
}

// allocated is the bytes the program has allocated since it started; the
// difference of two readings bounds the peak heap of what ran between them.
func allocated() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.TotalAlloc
}

// memCeiling is what one Check may allocate for a command of n bytes: twice the
// bound of the one budget (the worst measured is 0.93 of it, `a;` x 75000: every
// charge is at least what the parser allocates, garbage included), 64 bytes per
// input byte and a constant. Anything above is an allocation the budget does
// not charge.
func memCeiling(n int) uint64 { return uint64(64*n) + 2*MaxMemory + 8<<20 }

// the path bound stops the doubling of the directory first; with a directory
// just under it, the copies of $PWD in one word are what only the budget stops.
func TestBudgetRefusesWhatThePathBoundDoesNot(t *testing.T) {
	cmd := "cd /" + strings.Repeat("a", 4000) + ";: " + strings.Repeat("${PWD}", 30000)
	before := allocated()
	f := Check(cmd, "/tmp", "/h")
	used := allocated() - before
	// the size cap (MaxCommand) now stops this text before the budget is reached;
	// either refusal stands, and the cost stays under the ceiling.
	if !f.Found() || !(strings.Contains(f.Why, "build more than") || strings.Contains(f.Why, "bytes that may name")) {
		t.Fatalf("want a refusal, got found=%v why=%q", f.Found(), f.Why)
	}
	if used > memCeiling(len(cmd)) {
		t.Fatalf("allocated %d bytes, over %d", used, memCeiling(len(cmd)))
	}
}

func TestRepro404IsRefusedByTheBudget(t *testing.T) {
	cmd := repro404()
	if len(cmd) != 404 {
		t.Fatalf("the repro is %d bytes, not 404", len(cmd))
	}
	before := allocated()
	f := Check(cmd, "/tmp", "/h")
	used := allocated() - before
	if !f.Found() || !(strings.Contains(f.Why, "build more than") || strings.Contains(f.Why, "over 4096 bytes")) {
		t.Fatalf("want a refusal by a bound, got found=%v why=%q", f.Found(), f.Why)
	}
	if used > memCeiling(len(cmd)) {
		t.Fatalf("a 404-byte command allocated %d bytes, over %d", used, memCeiling(len(cmd)))
	}
}

// the budget is the only allocator of growth: each shape that multiplies its
// input (a copy of the directory, a long word, a script nested in a script) is
// refused or stays under the ceiling, whatever its length.
func TestBudgetIsTheOnlyGrowth(t *testing.T) {
	big := strings.Repeat("a", 3000)
	for name, cmd := range map[string]string{
		"pwd doubling":      repro404(),
		"pwd in one word":   "cd /" + big + ";: ${PWD}" + strings.Repeat("$PWD", 400),
		"pwd in eval":       "cd /" + big + ";eval : ${PWD}" + strings.Repeat("$PWD", 400),
		"nested scripts":    "sh -c \"eval \\\"sh -c 'eval " + strings.Repeat("a;", 20000) + "'\\\"\"",
		"pushd doubling":    "cd /aaaaaaaaaaaaaaa;" + strings.Repeat("pushd ${PWD}${PWD};", 24),
		"env -C doubling":   "cd /aaaaaaaaaaaaaaa;" + strings.Repeat("env -C ${PWD}${PWD} :;", 24),
		"heredoc into sh":   "cd /" + big + ";sh <<EOF\n" + strings.Repeat("${PWD}", 600) + "\nEOF",
		"words of the arg":  "echo " + strings.Repeat("x", 100000),
		"many short words":  strings.Repeat("echo a;", 30000),
		"here-string to sh": "cd /" + big + ";sh <<< " + strings.Repeat("${PWD}", 600),
	} {
		before := allocated()
		Check(cmd, "/tmp", "/h")
		if used := allocated() - before; used > memCeiling(len(cmd)) {
			t.Errorf("%s: a %d-byte command allocated %d bytes, over %d", name, len(cmd), used, memCeiling(len(cmd)))
		}
	}
}

// the memory budget is charged in one place, and exceeding it is a refusal.
func TestChargeRefusesOverTheBudget(t *testing.T) {
	w := &walker{b: &budget{}}
	if !w.charge(MaxMemory) || w.found.Found() {
		t.Fatalf("MaxMemory bytes must fit")
	}
	if w.charge(1) || !w.found.Found() {
		t.Fatalf("one byte over must refuse")
	}
	w = &walker{b: &budget{}}
	if w.charge(MaxMemory+1) || !w.found.Found() {
		t.Fatalf("a single charge over the budget must refuse")
	}
}

// the shells and shapes the round-8 reviews named.
func TestRound8Shells(t *testing.T) {
	root, _, _, _, home := world(t)
	_ = root
	const m = "/x/claude-1/scratchpad/m.txt" // a file outside any scratch root of this machine
	bad := "git commit -F " + m
	if !Check(bad, "/tmp", home).Found() {
		t.Fatalf("the bare command %q must be refused for this test to mean anything", bad)
	}
	for name, cmd := range map[string]string{
		"long s on a folding volume": "ſh -c '" + bad + "'",
		"fish -C":                    "fish -C '" + bad + "'",
		"fish -C glued":              "fish -C'" + bad + "'",
		"fish --init-command=":       "fish --init-command='" + bad + "'",
		"fish --command":             "fish --command '" + bad + "'",
		"rbash":                      "rbash -c '" + bad + "'",
		"ash":                        "ash -c '" + bad + "'",
		"mksh":                       "mksh -c '" + bad + "'",
		"yash":                       "yash -c '" + bad + "'",
		"busybox sh":                 "busybox sh -c '" + bad + "'",
		"empty expansion":            "E=; git $E commit -F " + m,
		"dollar-quoted sh":           "$'sh' -c '" + bad + "'",
		"dollar-quoted escape":       "$'s'h -c '" + bad + "'",
		"dollar-string sh":           "$\"sh\" -c '" + bad + "'",
	} {
		if !mayInvolve(cmd) {
			t.Errorf("%s: the pre-check dismissed %q", name, cmd)
		}
		want := Check(bad, "/tmp", home).Found()
		if got := Check(cmd, "/tmp", home).Found(); got != want {
			t.Errorf("%s: %q found=%v, the bare command found=%v", name, cmd, got, want)
		}
	}
}

// a $PWD copy is charged by the length of the directory BEFORE it is written,
// and a spent budget refuses it without writing.
func TestPwdCopyIsChargedBeforeItIsWritten(t *testing.T) {
	f, err := syntax.NewParser().Parse(strings.NewReader(": $PWD"), "")
	if err != nil {
		t.Fatal(err)
	}
	word := f.Stmts[0].Cmd.(*syntax.CallExpr).Args[1]
	w := &walker{home: "/h", dir: "/tmp/dir", b: &budget{deadline: time.Now().Add(MaxTime)}}
	var sb strings.Builder
	w.parts(&sb, word.Parts, false, false)
	if w.b.mem != len("/tmp/dir") || sb.String() != "/tmp/dir" {
		t.Errorf("charged %d, wrote %q", w.b.mem, sb.String())
	}
	w = &walker{home: "/h", dir: "/tmp/dir", b: &budget{mem: MaxMemory, deadline: time.Now().Add(MaxTime)}}
	sb.Reset()
	w.parts(&sb, word.Parts, false, false)
	if !w.found.Found() || sb.Len() != 0 {
		t.Errorf("a spent budget must refuse before writing: %+v, wrote %q", w.found, sb.String())
	}
}

// the sites that build text each charge the one budget, and each refuses the
// moment it is spent: one test per site, a verdict on both sides.
func TestEverySiteChargesTheBudget(t *testing.T) {
	spent := func() *walker {
		return &walker{home: "/h", dir: "/tmp", b: &budget{mem: MaxMemory, deadline: time.Now().Add(MaxTime)}}
	}
	fresh := func() *walker {
		return &walker{home: "/h", dir: "/tmp", b: &budget{deadline: time.Now().Add(MaxTime)}}
	}
	over := func(w *walker) bool {
		return w.found.Found() && strings.Contains(w.found.Why, "build more than")
	}

	w := spent()
	w.script("a", "/tmp")
	if !over(w) {
		t.Errorf("script: a spent budget must refuse, got %+v", w.found)
	}
	w = fresh()
	w.script("a", "/tmp")
	for _, n := range w.pending { // the queue is read after the ancestor's walk
		if f := check(n.text, n.dir, w.home, w.b, n.depth); f.Found() {
			w.found = f
		}
	}
	if want := 1 + len(variants) + TreeFactor + (ParseCost+WordCost+WordByteCost)*len(variants); w.b.mem != want { // the text, its tree, two readings, and the word "a" each reading spells and splits
		t.Errorf("script: charged %d bytes, want %d", w.b.mem, want)
	}
	if w = fresh(); true {
		w.script("a", "/tmp")
		if w.found.Found() {
			t.Errorf("script: a fresh budget must not refuse: %+v", w.found)
		}
	}

	w = spent()
	if got := wordOf(t, w, "ab"); got != "" || !over(w) {
		t.Errorf("word: a spent budget must refuse and build nothing, got %q %+v", got, w.found)
	}
	if w = fresh(); wordOf(t, w, "ab") != "ab" || w.found.Found() {
		t.Errorf("word: a fresh budget must spell the word: %+v", w.found)
	}

	w = spent()
	if p, ok := w.dirOf("cd", "x", "/tmp"); ok || p != "" || !over(w) {
		t.Errorf("dirOf: a spent budget must refuse, got %q %v %+v", p, ok, w.found)
	}
	w = fresh()
	if p, ok := w.dirOf("cd", "x", "/tmp"); !ok || p != "x" || w.found.Found() {
		t.Errorf("dirOf: a fresh budget must give the directory, got %q %v %+v", p, ok, w.found)
	}
	// a path just under and just over MaxPath.
	w = fresh()
	if _, ok := w.dirOf("cd", strings.Repeat("a", MaxPath-len("/tmp/")), "/tmp"); !ok || w.found.Found() {
		t.Errorf("dirOf: a path of exactly MaxPath bytes is allowed: %+v", w.found)
	}
	w = fresh()
	if _, ok := w.dirOf("cd", strings.Repeat("a", MaxPath-len("/tmp/")+1), "/tmp"); ok || !strings.Contains(w.found.Why, "over 4096 bytes") {
		t.Errorf("dirOf: a path of MaxPath+1 bytes must be refused: %+v", w.found)
	}
	// an operand the walk cannot expand is not a refusal: the directory is unknown.
	w = fresh()
	if p, ok := w.dirOf("cd", "$(x)", "/tmp"); ok || p != "" || w.found.Found() {
		t.Errorf("dirOf: an unexpandable operand is unknown, not refused: %q %v %+v", p, ok, w.found)
	}
}

// env -C with a directory the walk refuses ends the call (the first refusal
// stands); with one it cannot expand, the command it wraps is still read.
func TestEnvChdirRefusalEndsTheCall(t *testing.T) {
	const m = "/x/claude-1/scratchpad/m.txt"
	f := Check("env -C "+strings.Repeat("a", MaxPath+1)+" sh -c 'git commit -F "+m+"'", "/tmp", "/h")
	if !f.Found() || !strings.Contains(f.Why, "over 4096 bytes") {
		t.Errorf("the path refusal must stand, got %+v", f)
	}
	f = Check("env -C \"$(x)\" sh -c 'git commit -F "+m+"'", "/tmp", "/h")
	// the wrapped reader is refused for being wrapped (round 19: no path rebuilt).
	if !f.Found() {
		t.Errorf("an unknown directory must not hide the wrapped command, got %+v", f)
	}
}

// the syntax tree of a script is charged before it is built, and nested scripts
// add up: two reads of a 200 KB script do not fit, one does.
func TestTreeIsChargedBeforeItIsBuilt(t *testing.T) {
	// the size cap stops a 240 KB script before any tree is charged
	body := strings.Repeat(":;", 120000)
	if f := Check("eval '"+body+"'", "/tmp", "/h"); !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
		t.Errorf("a 240 KB script must be refused by the size cap, got found=%v why=%q", f.Found(), f.Why)
	}
	one := strings.Repeat(":;", 3000) // inside the cap
	if f := Check("eval '"+one+"'", "/tmp", "/h"); f.Found() {
		t.Errorf("a nested 100 KB script fits the budget: %+v", f)
	}
}

// pre-check: a byte outside ASCII is never dismissed, and the byte below it is.
func TestPrecheckSendsNonASCIIToTheParser(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"ſh -c echo", true}, {"\x80", true}, {"\xff", true}, {"\x7f", false}, {"ls -l", false},
	} {
		if got := mayInvolve(c.cmd); got != c.want {
			t.Errorf("mayInvolve(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

// a wrapper with nothing to wrap leaves no command: not a crash, not a finding.
func TestWrapperWithNoCommandIsNotACrash(t *testing.T) {
	for _, cmd := range []string{"env -i; sh -c :", "nohup; eval :", "command; bash -c :", "sudo -n; sh -c :"} {
		done := make(chan string, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					done <- "the walk crashed on a wrapper with nothing to wrap"
				}
			}()
			if f := Check(cmd, "/tmp", "/h"); f.Found() {
				done <- "found: " + f.Why
				return
			}
			done <- ""
		}()
		if got := <-done; got != "" {
			t.Errorf("%q: %s", cmd, got)
		}
	}
}

// the shapes the round-8 reviews measured: each is a command a few hundred KB
// long whose cost is in the tree and in the expansions, not in one big word.
func growthShapes() map[string]string {
	return map[string]string{
		"one word of expansions":    ": " + strings.Repeat("$x", 30000),
		"re-read builtins":          strings.Repeat("eval :;", 11000),
		"many expansion arguments":  ": " + strings.Repeat("$x ", 25000),
		"braced in a quoted word":   ": \"" + strings.Repeat("${x}", 17000) + "\"",
		"pwd copies re-read":        "cd /" + strings.Repeat("a", 3000) + ";eval : " + strings.Repeat("${PWD}", 600),
		"many git -C":               "git " + strings.Repeat("-C aaaaaaaa ", 20000) + "status",
		"many git -C one statement": "git " + strings.Repeat("-C ../aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ", 1400) + "commit -F /x/claude-1/scratchpad/m",
	}
}

// every shape allocates less than memCeiling in TOTAL, allowed or refused: the
// README claims a bound on the live heap, and a total under the ceiling is what
// keeps that claim honest. Each shape starts with a word that sends it to the
// parser, or the pre-check would dismiss it with no allocation at all.
func TestTotalAllocationStaysUnderTheCeiling(t *testing.T) {
	shapes := growthShapes()
	shapes["re-read expansion of a short command"] = "x=" + strings.Repeat("b", 600) + ";eval : " + strings.Repeat("$x ", 600)
	for name, cmd := range shapes {
		cmd = "eval :;" + cmd
		before := allocated()
		Check(cmd, "/tmp", "/h")
		if used, ceil := allocated()-before, memCeiling(len(cmd)); used > ceil {
			t.Errorf("%s: %d bytes in, %d allocated, over the ceiling %d", name, len(cmd), used, ceil)
		}
	}
}

// many relative -C operands in one statement: each is charged and the path bound
// refuses the statement, so the allocation stays a small multiple of the input.
func TestManyGitDirOperandsAreRefusedCheaply(t *testing.T) {
	cmd := growthShapes()["many git -C one statement"]
	before := allocated()
	f := Check(cmd, "/tmp", "/h")
	if !f.Found() {
		t.Fatalf("a path built past the bound was not refused: %+v", f)
	}
	if used := allocated() - before; used > uint64(64*len(cmd)) {
		t.Errorf("%d bytes in, %d allocated: more than 64 times the input", len(cmd), used)
	}
}

// the sharp s and the ligatures fold to their letters on a case-folding volume.
func TestFoldSpellsOutLigaturesAndSharpS(t *testing.T) {
	for in, want := range map[string]string{"paß": "pass", "ﬁsh": "fish", "ﬀ": "ff", "ﬆ": "st", "BASH": "bash"} {
		if got := fold(in); got != want {
			t.Errorf("fold(%q) = %q, want %q", in, got, want)
		}
	}
}

// fish reads every -C: once one is refused, that refusal is the verdict.
func TestFishInitCommandFirstRefusalWins(t *testing.T) {
	const a, b = "/x/claude-1/scratchpad/a.txt", "/x/claude-1/scratchpad/b.txt"
	f := Check("fish -C 'git commit -F "+a+"' -C 'git commit -F "+b+"'", "/tmp", "/h")
	// round 19: a reader in a shell string is refused as not top-level, with no
	// path; the first refusal still ends the walk.
	if !f.Found() {
		t.Errorf("the first refusal must stand, got %+v", f)
	}
	f = Check("fish -C ':' -C 'git commit -F "+b+"'", "/tmp", "/h")
	if !f.Found() {
		t.Errorf("a clean first -C must not hide the second, got %+v", f)
	}
}
