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
	// and a failure to set it (darwin does not always allow lowering it) is not
	// the test's verdict; the heap ceiling below is.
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
	stackLimit := int64(16 << 20)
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

// the bound: the test binary itself (about 40 MiB) and the worst input admitted.
// Measured over 100 runs: 42-50 MiB, so the bound is twice the worst; the exact
// assertions are the in-process ones above.
const maxNestRSS = 100 << 20

// a refused directory of git -C ends the call, as env -C does: the command it
// wraps is not read after the refusal.
func TestGitChdirRefusalEndsTheCall(t *testing.T) {
	const m = "/x/claude-1/scratchpad/m.txt"
	f := Check("git -C "+strings.Repeat("a", MaxPath+1)+" commit -F "+m, "/tmp", "/h")
	if !f.Found() || !strings.Contains(f.Why, "over 4096 bytes") {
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
