package cloneroot

import "testing"

// A command substitution inside a path word: bash concatenates its output with
// the text around it, so `/Users/$(whoami)/<root tail>/go-*` IS the clone root.
// A substitution ENDS the segment (tokenize.go, the backtick and `$(` arms), so
// the path around it is never one word and no rule sees the root — while the
// same position holding a PARAMETER is handled, which is why the rule's own
// tests cannot see the gap.
//
// This is go-gitsafe/gitsafe#231, pre-existing and left open on purpose: the
// fix changes how tokenize splits a word. The rows below pin TODAY'S answer, so
// that fixing #231 turns this test red and whoever does it comes here to move
// the five `false` rows to `true` — a gap nobody can forget is better than a
// comment.
func TestACommandSubstitutionInAPathIsNotSeenYet(t *testing.T) {
	tail := "/Documents/VCS/GIT/localhost"
	for _, c := range []struct {
		name, cmd string
		refused   bool
	}{
		// #231: each of these lists or searches the clone root once bash has
		// substituted, and each is allowed.
		{"backtick, find", "find /Users/`whoami`" + tail + " -name x", false},
		{"dollar-paren, find", "find /Users/$(whoami)" + tail + " -name x", false},
		{"backtick, glob", "ls -d /Users/`whoami`" + tail + "/go-*", false},
		{"dollar-paren, glob", "ls -d /Users/$(whoami)" + tail + "/go-*", false},
		{"substitution at the head", "ls -d $(echo /Users/someone)" + tail + "/go-*", false},

		// The control: the same shape with a PARAMETER is refused, so the five
		// rows above are a gap in the reading of substitutions, not a gap in
		// the rules themselves.
		{"a parameter, find", "find /Users/$USER" + tail + " -name x", true},
		{"a parameter, glob", "ls -d /Users/$USER" + tail + "/go-*", true},
	} {
		if f := CheckIn(c.cmd, home, ""); f.Found() != c.refused {
			if !c.refused {
				t.Errorf("%s: now %+v — if this is the fix, #231 is closed: set this row to true\n  %q",
					c.name, f, trunc(c.cmd))
				continue
			}
			t.Errorf("%s: %+v, refused want %v\n  %q", c.name, f, c.refused, trunc(c.cmd))
		}
	}
}
