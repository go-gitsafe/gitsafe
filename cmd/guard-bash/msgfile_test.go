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
	for name, cmd := range map[string]string{
		"subdirectory": "git commit -F " + root + "/mine/msg.txt",
		"clone .git":   "git commit -F " + cwd + "/.git/msg.txt",
	} {
		if out, _ := drive(t, in(cmd)); out != "" {
			t.Errorf("%s was refused:\n%s", name, out)
		}
	}
}
