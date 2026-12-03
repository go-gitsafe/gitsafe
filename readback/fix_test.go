package readback

import "testing"

func TestFixIsTheCorrectedLine(t *testing.T) {
	f := Check("go test ./... > out.txt 2>&1; cat out.txt")
	if !f.Found() {
		t.Fatal("not refused")
	}
	want := "go test ./... > out.txt 2>&1 && brief -n 20 -- cat out.txt"
	if got := f.Fix(); got != want {
		t.Errorf("Fix = %q, want %q", got, want)
	}
	if g := Check(f.Fix()); g.Found() {
		t.Errorf("the fix is itself refused: %+v", g)
	}
	if (Finding{}).Fix() != "" {
		t.Error("zero finding has a fix")
	}
}

func TestFixNeedsAFinding(t *testing.T) {
	if got := (Finding{whole: true, Reader: "cat f"}).Fix(); got != "" {
		t.Errorf("a finding with no writer offered %q", got)
	}
}

// ⛔ A copied line that drops a statement runs the command somewhere else, or
// skips a step: offer none unless the line is exactly writer + plain reader.
func TestFixIsWithheldWhenACopyWouldChangeTheCommand(t *testing.T) {
	for _, c := range []string{
		"cd /repo/a && git commit -m x > o.txt 2>&1; cat o.txt",
		"go build > o.txt 2>&1; go vet ./...; cat o.txt",
		"go build > o.txt 2>&1; cat o.txt | grep FAIL",
	} {
		f := Check(c)
		if !f.Found() {
			t.Fatalf("%q: not refused", c)
		}
		if got := f.Fix(); got != "" {
			t.Errorf("%q: offered %q", c, got)
		}
	}
}
