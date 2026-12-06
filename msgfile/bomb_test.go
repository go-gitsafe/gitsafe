//go:build linux || darwin

package msgfile

import (
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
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
	if !f.Found() || !strings.Contains(f.Why, "build more than") {
		t.Fatalf("want a refusal by the memory budget, got found=%v why=%q", f.Found(), f.Why)
	}
	if g := Check(repro404(), "/tmp", "/h"); !g.Found() {
		t.Fatalf("the 404-byte repro must be refused")
	}
	if used := allocated() - before; used > 128<<20 {
		t.Fatalf("the refusal cost %d bytes", used)
	}
}

// nestBombs are texts whose parse recurses one level per opener: unclosed and
// closed, alone and after a flat prefix, at 8 KiB, 64 KiB and the admitted maximum.
func nestBombs() map[string]string {
	out := map[string]string{}
	for _, o := range []struct{ open, close string }{{"(", ")"}, {"$((", "))"}, {"a[", "]"}, {"{ ", "; }"}} {
		for _, n := range []int{8 << 10, 64 << 10, 128 << 10} {
			k := n / len(o.open)
			// `eval` sends the text to the parser; without a trigger it is never built
			flat := "eval a;" + strings.Repeat("a;", 1000)
			out["unclosed "+o.open+" "+strconv.Itoa(n)] = "eval a;" + strings.Repeat(o.open, k)
			out["closed "+o.open+" "+strconv.Itoa(n)] = "eval a;" + strings.Repeat(o.open, k/2) + "a" + strings.Repeat(o.close, k/2)
			out["prefixed "+o.open+" "+strconv.Itoa(n)] = flat + strings.Repeat(o.open, k)
		}
	}
	return out
}

// ⛔ The parser's goroutine stack is outside TotalAlloc and GOMEMLIMIT: before the
// nesting cap 8 KiB of `(` reached 104 MiB resident and one closed shape was
// allowed. The child must REFUSE every shape by name, and the parent reads the
// child's peak resident set (rusage) against a stated bound.
func TestNestingBombIsRefusedWithBoundedResidentSet(t *testing.T) {
	if os.Getenv("GITSAFE_NEST_CHILD") == "1" {
		for name, cmd := range nestBombs() {
			f := Check(cmd, "/tmp", "/h")
			if !f.Found() || !strings.Contains(f.Why, "nested more than") {
				t.Errorf("%s: want the nesting refusal, got found=%v why=%q", name, f.Found(), f.Why)
			}
		}
		// the worst input the cap admits: the deepest nesting after the largest flat text
		for _, o := range []string{"(", "$((", "a[", "{ "} {
			c := "eval a;" + strings.Repeat("a;", 70000) + strings.Repeat(o, MaxNest/len(o)-1) + "a" + strings.Repeat(map[string]string{"(": ")", "$((": "))", "a[": "]", "{ ": "; }"}[o], MaxNest/len(o)-1)
			if f := Check(c, "/tmp", "/h"); f.Found() && strings.Contains(f.Why, "nested more than") {
				t.Errorf("the deepest admitted %q nesting is refused: %q", o, f.Why)
			}
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	cmd := exec.Command(exe, "-test.run", "^TestNestingBombIsRefusedWithBoundedResidentSet$", "-test.count=1")
	cmd.Env = append(os.Environ(), "GITSAFE_NEST_CHILD=1", "GOMEMLIMIT=256MiB")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the nesting child failed: %v\n%.3000s", err, out)
	}
	ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		t.Skip("no rusage")
	}
	peak := int64(ru.Maxrss) // bytes on darwin, KiB on linux
	if runtime.GOOS == "linux" {
		peak <<= 10
	}
	t.Logf("peak resident set of the child: %d MiB", peak>>20)
	limit := int64(maxNestRSS)
	if raceOn {
		limit *= 4 // measured 166-175 MiB under -race against 47 MiB without
	}
	if peak > limit {
		t.Errorf("peak resident set %d MiB, over %d MiB", peak>>20, limit>>20)
	}
}

// the bound: the test binary itself, the 256 KiB inputs and a stack of MaxNest levels.
const maxNestRSS = 64 << 20
