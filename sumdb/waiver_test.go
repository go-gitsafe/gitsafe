package sumdb

import (
	"strings"
	"testing"
)

func TestWaiverNeedsAPlainReason(t *testing.T) {
	for _, bad := range []string{"", "   ", "\t\n", "a​b", "x\x00y", "a‮b"} {
		if _, err := Waiver("--no-sumdb", bad); err == nil || !strings.Contains(err.Error(), "--no-sumdb") {
			t.Errorf("%q accepted or unnamed: %v", bad, err)
		}
	}
	got, err := Waiver("--no-sumdb", "  private\n mirror  ")
	if err != nil || got != "private mirror" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestStampKeepsTheReasonInert(t *testing.T) {
	s, err := Stamp("Tagged", "--no-sumdb", "see @bob #12 `x` ``y``")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "Tagged WITHOUT waiting for the checksum database (--no-sumdb): ``` see @bob #12 `x` ``y`` ```") {
		t.Fatalf("%q", s)
	}
	if _, err := Stamp("Tagged", "--no-sumdb", ""); err == nil {
		t.Fatal("an empty reason was stamped")
	}
}
