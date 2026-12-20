package msgfile

import (
	"strings"
	"testing"
)

// copiedWordShapes give the words of one here-string to many commands: each
// command copies them all.
func copiedWordShapes() map[string]string {
	many := func(words, copies, commands int, command string) string {
		return `cd "/a` + strings.Repeat(" x", words) + `"; { ` + strings.Repeat(command+"; ", commands) +
			`} <<< "` + strings.Repeat("$PWD ", copies) + `"`
	}
	return map[string]string{
		"120 xargs env -S fed 100":     many(2000, 100, 120, "xargs env -S foo"),
		"120 xargs env -S fed 10":      many(2000, 10, 120, "xargs env -S foo"),
		"120 xargs fed 100":            many(2000, 100, 120, "xargs foo"),
		"300 xargs fed 5":              many(2000, 5, 300, "xargs foo"),
		"one xargs env -S fed 600":     many(2000, 600, 1, "xargs env -S foo"),
		"long words for 60 env -S":     `cd /` + strings.Repeat("x", 3000) + `; { ` + strings.Repeat("xargs env -S foo; ", 60) + `} <<< "` + strings.Repeat("$PWD ", 600) + `"`,
		"long words given to env -S":   `cd /` + strings.Repeat("x", 3000) + `; ` + strings.Repeat("env -S foo"+strings.Repeat(` "$PWD"`, 80)+"; ", 8),
		"nested braces, 30 xargs each": many(2000, 30, 30, `{ xargs env -S foo; } <<< "$PWD"`),
	}
}

func TestRound26CopiedWordsStayUnderTheCeiling(t *testing.T) {
	for name, cmd := range copiedWordShapes() {
		before := allocated()
		Check(cmd, "/tmp", "/h")
		used, ceil := allocated()-before, memCeiling(len(cmd))
		t.Logf("%s: %d bytes in, %d allocated, ceiling %d", name, len(cmd), used, ceil)
		if used > ceil {
			t.Errorf("%s: %d bytes in, %d allocated, over the ceiling %d", name, len(cmd), used, ceil)
		}
	}
}

func TestRound26CopiesAreChargedBeforeTheyAreMade(t *testing.T) {
	outer := []string{"a", "b"}
	w := &walker{b: &budget{}, outer: outer}
	if got := w.given(nil); strings.Join(got, " ") != "a b" || w.b.mem != 2*FedCost {
		t.Fatalf("given is %q for %d bytes, want a b for %d", got, w.b.mem, 2*FedCost)
	}
	w = &walker{b: &budget{mem: MaxMemory - 2*FedCost + 1}, outer: outer}
	if got := w.given(nil); got != nil || !w.found.Found() {
		t.Errorf("over the budget, given is %q, found %v: want none and a refusal", got, w.found.Found())
	}
	w = &walker{b: &budget{mem: MaxMemory - 4}}
	if got := w.joined(outer); got != "a b" || w.found.Found() {
		t.Errorf("within the budget, joined is %q, found %v: want a b and no refusal", got, w.found.Found())
	}
	w = &walker{b: &budget{mem: MaxMemory - 3}}
	if got := w.joined(outer); got != "" || !w.found.Found() {
		t.Errorf("over the budget, joined is %q, found %v: want none and a refusal", got, w.found.Found())
	}
}

// The README states which commands pass and which are refused; a change here must
// change it too.
func TestRound26StatedGlobsAndMessages(t *testing.T) {
	for _, cmd := range []string{
		// a glob in a command that is not parsed, or behind a wrapper that is not
		// unwrapped.
		"git commit -m x *.go", "cd d && git commit -m x *.go", "(git commit -m x *.go)",
		"timeout 60 git tag *", `flock /tmp/l git commit -m "$M" *.go`,
		// the text of a message, at top level, in a subshell and behind a wrapper
		// that is unwrapped.
		"git commit -m 'refuse -F'", "(git commit -m 'refuse --file')", "timeout 60 git commit -m 'refuse --file'",
		"ghissue comment 1 --body 'refuse --body-file x'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q is refused now (%s): correct the README, which says it passes", cmd, f.Why)
		}
	}
	for _, cmd := range []string{
		"git commit -m x *.go && echo $?", `cd "$D" && git commit -m x *.go`, `git commit -m "$M" *.go`,
		"{ git commit -m x *.go; }", "sh -c 'git tag *'", "git commit -m 'été' *.go", "git commit -m fix *.go",
		`timeout 60 git commit -m "$M" *.go`, `(git commit -m "$M" *.go)`, "f() { git commit -m x *.go; }",
		`bash -c "git commit -m 'refuse -F'"`, "flock /tmp/l git commit -m 'refuse --file'",
		"timeout 60 ghissue comment 1 --body 'refuse --body-file x'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted now: correct the README, which says it is refused", cmd)
		}
	}
}
