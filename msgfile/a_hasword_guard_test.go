package msgfile

import (
	"testing"
	"time"
)

// ⛔ both sides of the `j < 0` guard in hasWord (precheck.go): a word that is not
// in the text ends the search with false, a word that is there is found, also after
// a longer name that merely contains it. Without the guard the walk indexes before
// the start of the text; the panic is recovered into a failure naming the case, so
// the sweep reads an assertion, not luck. The file name sorts first so that this
// assertion runs before another test meets the same panic.
func TestHasWordGuardHoldsBothSides(t *testing.T) {
	// Without the guard a text that lacks the word loops forever (the search never
	// advances) or indexes before the text. The call runs in a goroutine with a
	// deadline, so a hang is a failure here and not a suite that never ends.
	type answer struct {
		got      bool
		panicked any
	}
	try := func(text, w string) (got bool, panicked any) {
		ch := make(chan answer, 1)
		go func() {
			var a answer
			defer func() { a.panicked = recover(); ch <- a }()
			a.got = hasWord(text, w)
		}()
		select {
		case a := <-ch:
			return a.got, a.panicked
		case <-time.After(2 * time.Second):
			return false, "no answer in 2s (the search does not end)"
		}
	}
	for _, c := range []struct {
		text, w string
		want    bool
	}{
		{"", "sh", false},
		{"abc", "sh", false},
		{"abc", "eval", false},
		{"push", "sh", false},
		{"mash", "sh", false},
		{"script.sh", "sh", false},
		{"echo trapped", "trap", false},
		{"sh", "sh", true},
		{"x; bash", "sh", true},
		{"eval x", "eval", true},
		{"trap x EXIT", "trap", true},
		{"mash sh", "sh", true},
		{"push; zsh", "sh", true},
	} {
		got, p := try(c.text, c.w)
		if p != nil || got != c.want {
			t.Errorf("hasWord(%q, %q): want %v, got %v (panic=%v)", c.text, c.w, c.want, got, p)
			return // a leaked spinning search is one too many already
		}
	}
}
