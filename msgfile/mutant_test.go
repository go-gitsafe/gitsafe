package msgfile

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ⛔ A MUTANT: the gate on the stacks must go red when a nested text is read inside
// the ancestor's walk again (the round-14 and round-15 regression: the stacks of 4 to
// 8 levels add up, 16.8 MiB and 66 MiB measured). The package is built with
// parse.go changed at the one line that queues a nested text, so that it is read
// with `check` on the spot, and the stacking shapes are run: the stack assertion of
// TestOneWorstCallHasBoundedResidentSet must fail, naming the bound. A suite that
// stays green on this mutant does not hold the property it claims.
func TestStackingShapesGoRedWhenTheNestedCheckIsInlined(t *testing.T) {
	if testing.Short() || raceOn {
		t.Skip("builds and runs a second test binary: not under -short or -race")
	}
	src, err := os.ReadFile("parse.go")
	if err != nil {
		t.Fatal(err)
	}
	const queued = "w.pending = append(w.pending, nested{text, dir, w.depth + w.nest + 1})"
	const inline = "if f := check(text, dir, w.home, w.b, w.depth+w.nest+1); f.Found() {\n\t\tw.found = f\n\t\treturn\n\t}"
	if strings.Count(string(src), queued) != 1 {
		t.Fatalf("parse.go no longer holds %q exactly once: rewrite the mutant", queued)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	mutated := filepath.Join(d, "parse.go")
	if err := os.WriteFile(mutated, []byte(strings.Replace(string(src), queued, inline, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(d, "overlay.json")
	js, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(wd, "parse.go"): mutated}})
	if err := os.WriteFile(overlay, js, 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(d, "mutant.test")
	build := exec.Command("go", "test", "-c", "-overlay="+overlay, "-o", bin, ".")
	build.Dir = wd
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the mutant does not build: %v\n%.3000s", err, out)
	}
	run := exec.Command(bin, "-test.run", "^TestOneWorstCallHasBoundedResidentSet$", "-test.count=1")
	run.Dir = wd
	run.Env = append(os.Environ(), "GITSAFE_CALL_ONLY=stack ", "GOMEMLIMIT=256MiB")
	out, err := run.CombinedOutput()
	if err == nil {
		t.Fatalf("the stacking shapes stayed GREEN on a build that reads each nested text inside the walk:\n%.3000s", out)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, " bytes, over the bound of ") {
			t.Log(strings.TrimSpace(l))
		}
	}
	if !strings.Contains(string(out), " bytes, over the bound of ") {
		t.Errorf("the mutant failed, but not on the stack bound:\n%.3000s", out)
	}
}
