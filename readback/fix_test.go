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
