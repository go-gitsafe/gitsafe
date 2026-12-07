package msgfile

import "testing"

// ⛔ both sides of the `len(words) == 0` guard after the unwrap loop in parse.go:
// a bare wrapper returns (admitted, no panic), the same wrapper followed by a
// command reaches the switch below it (the message-file commit is found, the plain
// one is not). The panic of a missing guard is recovered into a failure naming the
// guard. The file name sorts first so that this assertion runs, and fails, before
// any other test of the package meets the same panic and takes the binary down.
func TestUnwrapGuardHoldsBothSides(t *testing.T) {
	root, _, _, durable, home := world(t)
	msg := root + "/m.txt"
	run := func(cmd, cwd string) (f Finding, panicked any) {
		defer func() { panicked = recover() }()
		return Check(cmd, cwd, home), nil
	}
	for _, cmd := range []string{"env", "nohup", "command", "exec", "env -i", "nice -n 5", "time", "env FOO=1",
		// a call with no word at all reaches the guard before the loop runs
		"FOO=1", "FOO=1 BAR=2", ">/dev/null", "FOO=1 >/dev/null",
		// a word that expands to nothing leaves no word either
		"E=; $E", "E=; $E $E", `E=; "$E"x; $E`} {
		if f, p := run(cmd, durable); p != nil || f.Found() {
			t.Errorf("%q: nothing to run after the unwrap: want admitted without a panic, got found=%v panic=%v", cmd, f.Found(), p)
		}
	}
	for _, w := range []string{"env", "nohup", "command", "exec"} {
		cmd := w + " git commit -F " + msg
		if f, p := run(cmd, durable); p != nil || !f.Found() {
			t.Errorf("%q: a wrapped message-file commit must be found: found=%v panic=%v", cmd, f.Found(), p)
		}
		cmd = w + " git commit -m subject"
		if f, p := run(cmd, durable); p != nil || f.Found() {
			t.Errorf("%q: a wrapped plain commit must be admitted: found=%v panic=%v", cmd, f.Found(), p)
		}
	}
}
