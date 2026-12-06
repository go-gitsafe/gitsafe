package msgfile

import (
	"strings"
	"testing"
	"time"
)

// hasWord must answer false, never panic, when the word is absent: the loop
// ends on the first miss, and a verdict (not a crash) says so.
func TestHasWordAbsentIsFalseWithoutPanic(t *testing.T) {
	for _, c := range []struct{ text, word string }{
		{"", "sh"}, {"ab", "eval"}, {"ab", "sh"}, {"push", "sh"}, {"x trap", "eval"}, {"mash mash", "sh"},
	} {
		type verdict struct {
			got      bool
			panicked any
		}
		done := make(chan verdict, 1)
		go func() {
			var v verdict
			defer func() {
				v.panicked = recover()
				done <- v
			}()
			v.got = hasWord(c.text, c.word)
		}()
		select {
		case v := <-done:
			if v.panicked != nil {
				t.Errorf("hasWord(%q, %q) panicked: %v", c.text, c.word, v.panicked)
			} else if v.got {
				t.Errorf("hasWord(%q, %q) = true, want false", c.text, c.word)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("hasWord(%q, %q) did not return: the loop does not end on a miss", c.text, c.word)
		}
	}
}

// ⛔ The size cap has two sides: a long legitimate commit message (it reaches the
// parser, because it says "commit" and "file") is allowed up to the cap, and a
// command over the cap that reaches the parser is refused (fail closed).
func TestLongLegitimateCommandsPassAndOverTheCapFails(t *testing.T) {
	_, _, _, _, home := world(t)
	body := func(n int) string {
		return strings.Repeat("fix the file handling in the parser. ", n/37+1)[:n]
	}
	for _, n := range []int{100 << 10, MaxCommand - 64} {
		cmd := "git commit -m '" + body(n) + "'"
		if len(cmd) > MaxCommand {
			t.Fatalf("test command is %d bytes, over the cap", len(cmd))
		}
		if !mayInvolve(cmd) {
			t.Fatalf("a %d byte commit command does not reach the parser: the test would prove nothing", n)
		}
		if f := Check(cmd, "/", home); f.Found() {
			t.Errorf("a %d byte legitimate commit was refused: %s", n, f.String())
		}
	}
	over := "git commit -m '" + body(MaxCommand) + "'"
	if len(over) <= MaxCommand || !mayInvolve(over) {
		t.Fatalf("over-the-cap command is %d bytes or does not reach the parser", len(over))
	}
	if f := Check(over, "/", home); !f.Found() {
		t.Error("a commit command over the cap was not refused")
	}
}
