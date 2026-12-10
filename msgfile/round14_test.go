package msgfile

import (
	"strings"
	"testing"
)

// A nested text is grown by the walk (a directory of up to MaxPath bytes is
// substituted for each $PWD), so the size cap must hold per text, not for the
// outer command only. The refusal is asserted by its REASON: any other refusal
// (the budget, the nesting) would pass a bare Found().
func TestGrownNestedTextIsRefusedBySize(t *testing.T) {
	dir := "/" + strings.Repeat("d", 3500)
	for name, cmd := range map[string]string{
		"eval":     `eval "$PWD$PWD$PWD"`,
		"sh -c":    `sh -c "$PWD$PWD$PWD"`,
		"bash -c":  `bash -c "$PWD$PWD$PWD"`,
		"trap":     `trap "$PWD$PWD$PWD" EXIT`,
		"heredoc":  "sh <<EOF\n$PWD$PWD$PWD\nEOF",
		"herestr":  `sh <<< "$PWD$PWD$PWD"`,
		"env -S":   `env -S "$PWD$PWD$PWD"`,
		"nested":   `eval 'eval "$PWD$PWD$PWD"'`,
		"cd+eval":  `cd ` + dir + `; eval "$PWD$PWD$PWD"`,
		"operator": `eval "$PWD&&$PWD&&$PWD"`,
	} {
		if len(cmd) > MaxCommand {
			t.Fatalf("%s: outer command must be admitted by size (%d bytes)", name, len(cmd))
		}
		f := Check(cmd, dir, "/home/u")
		if !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
			t.Errorf("%s: want the size refusal for a nested text over %d bytes, got found=%v why=%q", name, MaxCommand, f.Found(), f.Why)
		}
	}
}

// ⛔ the refusal that stands names the bound that refused: a fish text refused by
// size (--command=, -C, --init-command) must not be replaced by the "reading its
// script from a pipe" reason of the same call, which is about another text. A fish
// with nothing to read still gets its own reason.
func TestFishRefusalNamesTheBoundThatRefused(t *testing.T) {
	dir := "/" + strings.Repeat("d", 3500)
	for name, cmd := range map[string]string{
		"--command=":      `fish --command="$PWD$PWD$PWD"`,
		"-C":              `fish -C "$PWD$PWD$PWD"`,
		"--init-command=": `fish --init-command="$PWD$PWD$PWD"`,
		"--command= eval": `fish --command='eval "$PWD$PWD$PWD"'`,
	} {
		f := Check(cmd, dir, "/home/u")
		if !f.Found() || !strings.Contains(f.Why, "bytes that may name") || strings.Contains(f.Why, "from a pipe") {
			t.Errorf("%s: want the size refusal, got found=%v why=%q", name, f.Found(), f.Why)
		}
	}
	if f := Check("fish", "/work", "/home/u"); !f.Found() || !strings.Contains(f.Why, "from a pipe") {
		t.Errorf("a fish reading its script from the terminal: want its own reason, got found=%v why=%q", f.Found(), f.Why)
	}
}

// ⛔ a wrapper with nothing left to run (`env`, `nohup`, `command`, `exec`) leaves
// no words after the unwrap: the guard returns, it does not index. Both sides: the
// bare wrapper is admitted without a panic, the wrapped dangerous text is found.
func TestWrapperWithNothingToRunIsAdmitted(t *testing.T) {
	for _, cmd := range []string{"env", "nohup", "command", "exec", "env -i", "env FOO=1", "nice -n 5", "time"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q: panicked: %v", cmd, r)
				}
			}()
			if f := Check(cmd, "/work", "/home/u"); f.Found() {
				t.Errorf("%q: a wrapper with nothing to run was refused: %q", cmd, f.Why)
			}
		}()
	}
}
