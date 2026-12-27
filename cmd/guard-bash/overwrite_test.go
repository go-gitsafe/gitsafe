package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The payload's cwd reaches the overwrite rule: a version from git is refused
// over a modified file, allowed over a clean one, and allowed with the escape.
func TestOverwriteReadsCwd(t *testing.T) {
	t.Setenv("GITSAFE_ALLOW_DISCARD", "")
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	file := filepath.Join(dir, "a.go")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("one\n")
	git("add", "a.go")
	git("commit", "-q", "-m", "one")

	in := `{"cwd":` + jsonString(dir) + `,"tool_input":{"command":"git show HEAD:a.go > a.go"}}`
	if out, _ := drive(t, in); out != "" {
		t.Errorf("refused over a clean file:\n%s", out)
	}
	write("two\n")
	out, _ := drive(t, in)
	for _, want := range []string{`"deny"`, "neither staged nor committed", "in a command of its own"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, out)
		}
	}
	t.Setenv("GITSAFE_ALLOW_DISCARD", "1")
	if out, _ := drive(t, in); out != "" {
		t.Errorf("refused in spite of the escape:\n%s", out)
	}
}
