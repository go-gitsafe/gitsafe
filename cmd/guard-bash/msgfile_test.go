package main

import (
	"strings"
	"testing"
)

// A message file directly in the scratchpad root is refused through the whole
// hook, naming the file and the way out; a subdirectory and the clone's .git
// pass. There is no escape to try.
func TestMessageFileInTheScratchpadRoot(t *testing.T) {
	const cwd = "/Users/someone/Documents/VCS/GIT/localhost/go-gitsafe-gitsafe"
	const root = "/private/tmp/claude-501/proj/sess/scratchpad"
	in := func(cmd string) string {
		return `{"cwd":"` + cwd + `","tool_input":{"command":"` + cmd + `"}}`
	}
	out, _ := drive(t, in("git commit -F "+root+"/msg.txt"))
	for _, want := range []string{`"deny"`, root + "/msg.txt", "shared", "Parallel agents", ".git"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, out)
		}
	}
	if out, _ := drive(t, in("ghpr go-gitsafe/gitsafe create --body-file "+root+"/b.md")); !strings.Contains(out, `"deny"`) {
		t.Errorf("a pull request body from the root was not refused:\n%s", out)
	}
	// a refusal of the whole command names no path and quotes no text: the
	// sentence does not show the holes.
	out, _ = drive(t, in("echo "+strings.Repeat("$(echo ", 20)+"git commit -F f"+strings.Repeat(")", 20)))
	if !strings.Contains(out, "Refused: commands nested more than") || !strings.Contains(out, `flatten it.\n\nParallel`) || strings.Contains(out, "It matched") {
		t.Errorf("a refusal without a path reads badly:\n%s", out)
	}
	out, _ = drive(t, in("timeout 5 git commit -F /srv/m.txt"))
	if !strings.Contains(out, "Refused: a message reader") || !strings.Contains(out, `It matched timeout\n`) {
		t.Errorf("a refusal without a path reads badly:\n%s", out)
	}
	for name, cmd := range map[string]string{
		"subdirectory": "git commit -F " + root + "/mine/msg.txt",
		"clone .git":   "git commit -F " + cwd + "/.git/msg.txt",
	} {
		if out, _ := drive(t, in(cmd)); out != "" {
			t.Errorf("%s was refused:\n%s", name, out)
		}
	}
}
