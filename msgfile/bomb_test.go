//go:build linux || darwin

package msgfile

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ⛔ A bomb test asserts a REFUSAL under a memory limit, not an out-of-memory
// death. The parent runs this binary again with GOMEMLIMIT set and the child
// lowers its address-space limit (`ulimit -v`) before it parses the 404-byte
// repro: with no budget the child would be killed or crash with "out of memory",
// and the parent would see a non-zero exit.
func TestBombRefusesUnderMemoryLimits(t *testing.T) {
	if os.Getenv("GITSAFE_BOMB_CHILD") == "1" {
		bombChild(t)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	cmd := exec.Command(exe, "-test.run", "^TestBombRefusesUnderMemoryLimits$", "-test.count=1")
	cmd.Env = append(os.Environ(), "GITSAFE_BOMB_CHILD=1", "GOMEMLIMIT=256MiB")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the bomb child died instead of refusing: %v\n%.2000s", err, out)
	}
	if strings.Contains(string(out), "out of memory") {
		t.Fatalf("out of memory:\n%.2000s", out)
	}
}

func bombChild(t *testing.T) {
	debug.SetMemoryLimit(256 << 20)
	// the address space: the Go runtime reserves a lot, so the limit is generous
	// and a failure to set it is not the test's verdict; the heap ceiling below is.
	// ⛔ On darwin the setrlimit FAILS (measured: "invalid argument") and the error
	// is discarded here, so the address-space bound is exercised on the linux
	// lanes only; on macOS the evidence is GOMEMLIMIT plus the StackSys read.
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_AS, &lim); err == nil {
		const want = 8 << 30
		if lim.Cur > want {
			lim.Cur = want
			_ = syscall.Setrlimit(syscall.RLIMIT_AS, &lim)
		}
	}
	before := allocated()
	f := Check("cd /"+strings.Repeat("a", 4000)+";: "+strings.Repeat("${PWD}", 30000), "/tmp", "/h")
	if !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
		t.Fatalf("want a refusal by the size bound, got found=%v why=%q", f.Found(), f.Why)
	}
	if g := Check(repro404(), "/tmp", "/h"); !g.Found() {
		t.Fatalf("the 404-byte repro must be refused")
	}
	if used := allocated() - before; used > 128<<20 {
		t.Fatalf("the refusal cost %d bytes", used)
	}
}

// ⛔ The parser's goroutine stack is outside TotalAlloc and GOMEMLIMIT: 8 KiB of
// `(` once reached 104 MiB resident, and operator chains of 18 KB, which no count
// of openers sees, 77 MiB. The child runs EVERY recursion shape of
// recursionShapes (each reviewer's, closed and open, from 8 KiB to 150 KB) and the
// admitted worst, and reports in-process what is exact under load (the stack the
// runtime took, the bytes allocated, the verdict per shape); the parent asserts
// those, then the peak resident set of the child (rusage) against a looser bound
// that the worst admitted input stays at least twice under.
func TestNestingBombIsRefusedWithBoundedResidentSet(t *testing.T) {
	if os.Getenv("GITSAFE_NEST_CHILD") == "1" {
		admitted, refused := 0, 0
		for name, cmd := range recursionShapes() {
			f := Check(cmd, "/tmp", "/h")
			switch {
			case len(cmd) > MaxCommand && (!f.Found() || !strings.Contains(f.Why, "bytes that may name")):
				t.Errorf("%s (%d bytes): want the size refusal, got found=%v why=%q", name, len(cmd), f.Found(), f.Why)
			case f.Found():
				refused++
			default:
				admitted++
			}
		}
		// the worst the bounds admit: the longest text of the deepest nesting
		for _, o := range []string{"(", "$((", "a[", "{ "} {
			cl := map[string]string{"(": ")", "$((": "))", "a[": "]", "{ ": "; }"}[o]
			c := "eval a;" + strings.Repeat("a;", 1000) + strings.Repeat(o, MaxNest/len(o)-1) + "a" + strings.Repeat(cl, MaxNest/len(o)-1)
			if f := Check(c, "/tmp", "/h"); f.Found() && strings.Contains(f.Why, "groupings") {
				t.Errorf("the deepest admitted %q nesting is refused: %q", o, f.Why)
			}
		}
		// the grown class (reviewers' round 13): a 4 KB command whose nested text
		// is the long directory repeated; each must be refused by size.
		dir := "/" + strings.Repeat("d", 4000)
		for _, c := range []string{
			`eval "$PWD$PWD$PWD"`, `eval "$PWD&&$PWD&&$PWD"`, `eval "$PWD;$PWD;$PWD"`,
			`sh -c "$PWD$PWD$PWD"`, "sh <<EOF\n$PWD$PWD$PWD\nEOF", `trap "$PWD$PWD$PWD" EXIT`,
		} {
			if f := Check(c, dir, "/h"); !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
				t.Errorf("grown %q: want the size refusal, got found=%v why=%q", c, f.Found(), f.Why)
			}
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Printf("NEST|admitted=%d|refused=%d|stacksys=%d\n", admitted, refused, m.StackSys)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	cmd := exec.Command(exe, "-test.run", "^TestNestingBombIsRefusedWithBoundedResidentSet$", "-test.count=1")
	cmd.Env = append(os.Environ(), "GITSAFE_NEST_CHILD=1", "GOMEMLIMIT=256MiB")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the nesting child failed: %v\n%.3000s", err, out)
	}
	var admitted, refused int
	var stack int64
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "NEST|") {
			if _, err := fmt.Sscanf(l, "NEST|admitted=%d|refused=%d|stacksys=%d", &admitted, &refused, &stack); err != nil {
				t.Fatalf("unreadable child line %q: %v", l, err)
			}
		}
	}
	if admitted == 0 || refused == 0 {
		t.Fatalf("the child did not run both kinds of shape: admitted=%d refused=%d\n%.2000s", admitted, refused, out)
	}
	// exact under load: the goroutine stacks the runtime reserved. A tree of
	// maxTreeDepth levels costs about 2 KiB a level.
	stackLimit := int64(maxStackSys)
	if raceOn {
		stackLimit *= 4
	}
	if stack > stackLimit {
		t.Errorf("the parser's stacks took %d MiB, over %d MiB", stack>>20, stackLimit>>20)
	}
	ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		t.Skip("no rusage")
	}
	peak := int64(ru.Maxrss) // bytes on darwin, KiB on linux
	if runtime.GOOS == "linux" {
		peak <<= 10
	}
	t.Logf("%d shapes admitted, %d refused; stacks %d MiB; peak resident set of the child: %d MiB", admitted, refused, stack>>20, peak>>20)
	limit := int64(maxNestRSS)
	if raceOn {
		limit *= 4 // the race detector shadows memory: measured 166-175 MiB under -race
	}
	if peak > limit {
		t.Errorf("peak resident set %d MiB, over %d MiB", peak>>20, limit>>20)
	}
}

// the bound for the SUM of every shape in one process: measured over 100 runs,
// 41-50 MiB; the bound is 2 times that worst (100 MiB). The exact assertions are
// the in-process ones above.
const maxNestRSS = 100 << 20

// maxStackSys is the authority on nesting: the goroutine stacks the runtime
// reserved (exact under load). Measured per shape, one child each, over the 121
// stacking shapes (29 are admitted and measured; the other 92 are refused before
// the parser runs, so no stack was measured for them) and the 211 admitted call shapes: the worst is 8 MiB on an idle
// machine and 12 MiB on a loaded one (the reviewers: 8.5 MiB over 634 shapes). The
// same shapes on a build that reads each nested text inside the ancestor's walk
// (TestStackingShapesGoRedWhenTheNestedCheckIsInlined) reach 16.8 MiB at least and
// 64 MiB at most. The bound sits between the two: 1.33 times the loaded worst, 2
// times the idle worst, and just under the lowest mutant value, so a regression
// that merely doubles the stacks is red. It is not loosened for load.
const maxStackSys = 16 << 20

// maxCallRSS bounds ONE call: a child that parses a single worst admitted text.
// Measured here over 30 runs of every admitted shape (211 of them, the nested-level
// shapes of round 15 included), one child each, on a machine at load 20+: the worst
// is 60 MiB, the worst stack 12 MiB (the child that parses nothing peaks at 7 MiB;
// the reviewers measured 24-39 MiB for the real hook; on an idle machine the same
// shapes peak at 31-52 MiB, the fable-class chains at 31-39 MiB with at most 1 MiB
// of stack). The bound is 2 times the worst measured (120 MiB); the exact
// assertion is the in-process stack check, 16 MiB.
const maxCallRSS = 120 << 20

// ⛔ One child per worst admitted shape: the sum above hides what one call costs,
// and this bound is the one a hook run at every tool call is held to.
func TestOneWorstCallHasBoundedResidentSet(t *testing.T) {
	// every recursion shape the cap admits, one child each
	var shapes []string
	for name, c := range callShapes() {
		if len(c.cmd) <= MaxCommand {
			shapes = append(shapes, name)
		}
	}
	if o := os.Getenv("GITSAFE_CALL_CHILD"); o != "" {
		c := callShapes()[o]
		f := Check(c.cmd, c.dir, "/h")
		fmt.Printf("VERDICT|%v\n", f.Found())
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Printf("CALL|stacksys=%d\n", m.StackSys)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	admittedGrown, admittedFable, admittedStack := 0, 0, 0
	defer func() {
		if admittedStack == 0 {
			t.Errorf("no stacking shape was admitted: the sum of nested stacks was not measured")
		}
		t.Logf("%d stacking shapes admitted", admittedStack)
		if os.Getenv("GITSAFE_CALL_ONLY") != "" {
			return // a class run alone (the mutant test) holds the others unmeasured
		}
		if admittedFable == 0 {
			t.Errorf("no fable-class shape was admitted: its stack was not measured")
		}
		t.Logf("%d fable-class shapes admitted", admittedFable)
		if admittedGrown == 0 {
			t.Errorf("no grown shape was admitted: the nested-level stack was not measured")
		}
		t.Logf("%d grown shapes admitted", admittedGrown)
	}()
	for _, o := range shapes {
		if p := os.Getenv("GITSAFE_CALL_ONLY"); p != "" && !strings.HasPrefix(o, p) {
			continue // the mutant test runs the stacking class alone
		}
		cmd := exec.Command(exe, "-test.run", "^TestOneWorstCallHasBoundedResidentSet$", "-test.count=1")
		cmd.Env = append(os.Environ(), "GITSAFE_CALL_CHILD="+o, "GOMEMLIMIT=256MiB")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: the child failed: %v\n%.2000s", o, err, out)
		}
		var stack int64
		for _, l := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(l, "CALL|") {
				if _, err := fmt.Sscanf(l, "CALL|stacksys=%d", &stack); err != nil {
					t.Fatalf("unreadable child line %q: %v", l, err)
				}
			}
		}
		if strings.HasPrefix(o, "grown") && strings.Contains(string(out), "VERDICT|false") {
			admittedGrown++
		}
		if strings.HasPrefix(o, "fable") && strings.Contains(string(out), "VERDICT|false") {
			admittedFable++
		}
		if strings.HasPrefix(o, "stack ") && strings.Contains(string(out), "VERDICT|false") {
			admittedStack++
		}
		stackLimit, limit := int64(maxStackSys), int64(maxCallRSS)
		if raceOn {
			stackLimit *= 4
			limit *= 4
		}
		if stack > stackLimit {
			t.Errorf("%q: stacks %d bytes, over the bound of %d bytes", o, stack, stackLimit)
		}
		ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
		if !ok {
			t.Skip("no rusage")
		}
		peak := int64(ru.Maxrss)
		if runtime.GOOS == "linux" {
			peak <<= 10
		}
		t.Logf("%q: stacks %d MiB, peak resident set %d MiB", o, stack>>20, peak>>20)
		if peak > limit {
			t.Errorf("%q: peak resident set %d MiB, over %d MiB", o, peak>>20, limit>>20)
		}
	}
}

// a refused directory of git -C ends the call, as env -C does: the command it
// wraps is not read after the refusal.
func TestGitChdirRefusalEndsTheCall(t *testing.T) {
	const m = "/x/claude-1/scratchpad/m.txt"
	f := Check("git -C "+strings.Repeat("a", MaxPath+1)+" commit -F "+m, "/tmp", "/h")
	// round 19: git -C is no longer tracked (a relative path is refused whatever
	// the directory), so the overlong operand is skipped and the file is judged.
	if !f.Found() || f.Path != m {
		t.Errorf("the path refusal must stand, got %+v", f)
	}
}

// a name over MaxName bytes is refused: the volume may take one (APFS: 255 UTF-16
// units), and nothing rests on a table staying short.
func TestLongCommandNameIsRefused(t *testing.T) {
	for _, nm := range []string{
		strings.Repeat("a", MaxName+1),
		"/usr/bin/" + strings.Repeat("ȿ", 128),
		strings.Repeat("日", 128),
		"env " + strings.Repeat("A", 300),
	} {
		f := Check("eval a; "+nm+" x", "/tmp", "/h")
		if !f.Found() || !strings.Contains(f.Why, strconv.Itoa(MaxName)+" bytes") {
			t.Errorf("%.40q: want the name refusal, got found=%v why=%q", nm, f.Found(), f.Why)
		}
	}
	if f := Check("eval a; "+strings.Repeat("a", MaxName)+" x", "/tmp", "/h"); f.Found() && strings.Contains(f.Why, "command name") {
		t.Errorf("a name of MaxName bytes is refused: %q", f.Why)
	}
	// the refusal ends the call: the words after the long name are not read as the
	// command they would wrap, so no other finding replaces it.
	const m = "/x/claude-1/scratchpad/m.txt"
	long := strings.Repeat("a", MaxName+1)
	for _, c := range []string{
		long + " commit -F " + m,
		long + " git commit -F " + m,
		long + " env git commit -F " + m,
		long + " sh -c 'git commit -F " + m + "'",
		long + " eval git commit -F " + m,
	} {
		f := Check("eval a; "+c, "/tmp", "/h")
		if !f.Found() || f.Path != "" || !strings.Contains(f.Why, "command name") {
			t.Errorf("%.60q: want only the name refusal, got %+v", c, f)
		}
	}
}

// the size cap is the first line behind the byte budget: no admitted text reaches
// the budget refusal of check, so the test charges the budget first.
func TestCheckRefusesWhenTheBudgetIsSpent(t *testing.T) {
	b := &budget{mem: MaxMemory, deadline: time.Now().Add(MaxTime), seen: map[seenKey]struct{}{}}
	f := check("eval a", "/tmp", "/h", b, 0)
	if !f.Found() || !strings.Contains(f.Why, "bytes of text and syntax tree") {
		t.Errorf("a spent budget must refuse, got %+v", f)
	}
	b = &budget{deadline: time.Now().Add(MaxTime), seen: map[seenKey]struct{}{}}
	if f := check("eval a", "/tmp", "/h", b, 0); f.Found() {
		t.Errorf("a fresh budget must not refuse: %+v", f)
	}
}
