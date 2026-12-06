//go:build linux || darwin

package msgfile

import (
	"os"
	"os/exec"
	"runtime/debug"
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
