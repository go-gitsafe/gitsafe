package main

import (
	"strings"
	"testing"
)

// ⛔ The msgfile row tells a message file in the shared root from a refusal to
// guess, so the false-refusal rate can be measured rather than estimated.
func TestMsgfileRowSeparatesAHitFromARefusalToGuess(t *testing.T) {
	check := rules("/cwd", "/home", "/tmpdir")["msgfile"]
	guess := check("bash")
	if !guess.Found || !strings.Contains(guess.Kind, "could not read or bound") {
		t.Errorf("a shell reading stdin: %+v, want the refusal-to-guess kind", guess)
	}
	if got := check("ls"); got.Found {
		t.Errorf("a plain command: %+v", got)
	}
}
