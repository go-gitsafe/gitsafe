package main

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
)

// hookcheck's corpus is what a correct guard-bash owes each command. It must hold
// against the guard-bash built from THIS tree: an installed hookcheck that exits 1
// on the guard it ships with is a defect in one of the two, and nothing else ran
// the two together.
func TestTheCorpusHoldsAgainstTheGuardBuiltFromThisTree(t *testing.T) {
	if testing.Short() {
		t.Skip("builds guard-bash")
	}
	bin := filepath.Join(t.TempDir(), "guard-bash")
	if out, err := exec.Command("go", "build", "-o", bin, "../guard-bash").CombinedOutput(); err != nil {
		t.Fatalf("go build guard-bash: %v\n%s", err, out)
	}
	var stdout, stderr bytes.Buffer
	if code := report([]string{bin}, &stdout, &stderr); code != 0 {
		t.Fatalf("hookcheck exits %d against the guard built from this tree:\n%s\n%s", code, stdout.String(), stderr.String())
	}
}
