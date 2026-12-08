package msgfile

import (
	"strings"
	"testing"
)

// ⛔ A second parser reader that bypassed check would parse a nested text with no
// MaxCommand cap. Every text the parser reads goes through check, so a text over
// the cap is refused whatever way it got there: handed to check directly (as a
// nested text is), and grown past the cap by $PWD substitution from a short
// outer command.
func TestAParserReaderWithoutTheCapIsRefused(t *testing.T) {
	big := "git commit -F " + evasionMsg + "; " + strings.Repeat("a", MaxCommand)
	f := check(big, evasionCwd, "/home/u", &budget{seen: map[seenKey]struct{}{}}, 1)
	if !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
		t.Fatalf("a nested text of %d bytes (cap %d) is not refused: %+v", len(big), MaxCommand, f)
	}

	cwd := evasionCwd + "/" + strings.Repeat("d", MaxPath-len(evasionCwd)-2)
	grow := "sh -c 'echo $PWD $PWD $PWD; git commit -F " + evasionMsg + "'"
	if len(grow) > MaxCommand/2 {
		t.Fatalf("the outer command is %d bytes, the test needs it short", len(grow))
	}
	if g := Check(grow, cwd, "/home/u"); !g.Found() {
		t.Fatalf("%q grown by $PWD past the cap is allowed", grow)
	}
}
