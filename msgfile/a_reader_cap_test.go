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
// A single-dash word whose tail spells a long option (`-xgit-dir`) is not that
// option: git refuses it, so it is an unknown option and is refused here, not read
// as `--git-dir` with a value.
func TestSingleDashWordIsNotALongGitOption(t *testing.T) {
	for _, o := range []string{"-xgit-dir", "-xnamespace", "-xsuper-prefix", "-xexec-path=a"} {
		cmd := "git " + o + " v commit -F " + evasionMsg
		if f := Check(cmd, evasionCwd, "/home/u"); !f.Found() {
			t.Errorf("%q is allowed", cmd)
		}
	}
}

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
