package msgfile

import (
	"os"
	"path/filepath"
	"testing"
)

// world builds a real scratchpad root, a subdirectory, a clone's .git and a
// durable directory under one temporary tree, and returns their resolved paths.
func world(t *testing.T) (root, sub, gitdir, durable, home string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "claude-501", "proj", "sess", "scratchpad")
	sub = filepath.Join(root, "agent-a")
	home = filepath.Join(base, "home")
	durable = filepath.Join(home, "Documents", "VCS", "GIT", "localhost", "repo")
	gitdir = filepath.Join(durable, ".git")
	for _, d := range []string{sub, gitdir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func TestRefusesEverySpelling(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	cases := []struct{ name, cmd string }{
		{"-F x", "git commit -F " + f},
		{"-Fx", "git commit -F" + f},
		{"--file=x", "git commit --file=" + f},
		{"--file x", "git commit --file " + f},
		{"cluster -aF x", "git commit -aF " + f},
		{"after -m", "git commit -m subject -F " + f},
		{"tag -F", "git tag -a v1.0.0 -F " + f},
		{"tag --file=", "git tag -a v1 --file=" + f},
		{"git -C", "git -C " + durable + " commit -F " + f},
		{"git -c", "git -c user.name=x commit -F " + f},
		{"ghissue", "ghissue go-gitsafe/gitsafe --new --body-file " + f},
		{"ghpr", "ghpr go-gitsafe/gitsafe create --body-file " + f},
		{"ghrel", "ghrel go-gitsafe/gitsafe edit v1 --body-file=" + f},
		{"ghrelease", "ghrelease --body-file " + f},
		{"double quoted", `git commit -F "` + f + `"`},
		{"single quoted", "git commit -F '" + f + "'"},
		{"chained", "git add -A && git commit -F " + f},
		{"env prefix", "GIT_TRACE=1 git commit -F " + f},
		{"nonexistent file is judged by its directory", "git commit -F " + root + "/not-yet.txt"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Check(c.cmd, durable, home)
			if !got.Found() {
				t.Fatalf("not refused: %s", c.cmd)
			}
			if got.Rule != "msgfile" || got.Match == "" || got.Why == "" || got.Path == "" {
				t.Fatalf("incomplete finding: %+v", got)
			}
		})
	}
}

func TestAllows(t *testing.T) {
	root, sub, gitdir, durable, home := world(t)
	cases := []struct{ name, cmd, cwd string }{
		{"subdirectory", "git commit -F " + sub + "/m.txt", durable},
		{"clone .git", "git commit -F " + gitdir + "/msg.txt", durable},
		{"durable dir", "git commit -F " + durable + "/m.txt", durable},
		{"relative to .git", "git commit -F .git/msg.txt", durable},
		{"stdin", "git commit -F -", durable},
		{"message flag", "git commit -m 'text -F " + root + "/m.txt'", durable},
		{"-m value that looks like -F", "git commit -m -F", durable},
		{"attached -m", "git commit -mF" + root + "/m.txt", durable},
		{"other git subcommand", "git log --file " + root + "/m.txt", durable},
		{"unrelated tool", "other --body-file " + root + "/m.txt", durable},
		{"ghpr without a file", "ghpr go-gitsafe/gitsafe create --body 'x'", durable},
		{"quoted prose", "echo 'git commit -F " + root + "/m.txt'", durable},
		{"after --", "git commit -- -F " + root + "/m.txt", durable},
		{"unexpanded env var", "git commit -F $MSG", durable},
		{"unexpanded env var in a path", "git commit -F ${SCRATCH}/m.txt", durable},
		{"command substitution", "git commit -F $(mktemp)", durable},
		{"backtick", "git commit -F `mktemp`", durable},
		{"dangling flag", "git commit -F", durable},
		{"empty command", "", durable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Check(c.cmd, c.cwd, home); got.Found() {
				t.Fatalf("refused %q: %+v", c.cmd, got)
			}
		})
	}
}

func TestRelativeAndCd(t *testing.T) {
	root, sub, _, durable, home := world(t)
	cases := []struct {
		name, cmd, cwd string
		want           bool
	}{
		{"relative in the root", "git commit -F m.txt", root, true},
		{"relative in a subdirectory", "git commit -F m.txt", sub, false},
		{"dot dot out of a subdirectory", "git commit -F ../m.txt", sub, true},
		{"dot dot into a subdirectory", "git commit -F ../agent-a/m.txt", sub, false},
		{"dot dot from durable", "git commit -F " + root + "/agent-a/../m.txt", durable, true},
		{"cd then relative", "cd " + root + " && git commit -F m.txt", durable, true},
		{"cd out again", "cd " + root + " && cd " + sub + " && git commit -F m.txt", durable, false},
		{"git -C moves a relative path", "git -C " + root + " commit -F m.txt", durable, true},
		{"git -C does not leak to the next command", "git -C " + root + " status; git commit -F m.txt", durable, false},
		{"cd with no argument is home", "cd && git commit -F m.txt", root, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Check(c.cmd, c.cwd, home).Found(); got != c.want {
				t.Fatalf("Check(%q) in %s = %v, want %v", c.cmd, c.cwd, got, c.want)
			}
		})
	}
}

func TestTilde(t *testing.T) {
	// The scratchpad root can sit under $HOME, so ~ and $HOME must expand.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := base
	root := filepath.Join(home, "claude-501", "p", "scratchpad")
	if err := os.MkdirAll(filepath.Join(root, "own"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{"git commit -F ~/claude-501/p/scratchpad/m.txt", true},
		{"git commit -F $HOME/claude-501/p/scratchpad/m.txt", true},
		{"git commit -F ${HOME}/claude-501/p/scratchpad/m.txt", true},
		{`git commit -F "~/claude-501/p/scratchpad/m.txt"`, true},
		{"git commit -F ~/claude-501/p/scratchpad/own/m.txt", false},
		{"git commit -F ~", false},
		{"cd ~/claude-501/p/scratchpad && git commit -F m.txt", true},
		{"cd $HOME/claude-501/p/scratchpad/own && git commit -F ../m.txt", true},
	} {
		if got := Check(c.cmd, "/", home).Found(); got != c.want {
			t.Errorf("Check(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
	if Check("git commit -F ~/x", "/", "").Found() {
		t.Error("an empty home must allow, not guess")
	}
}

func TestSymlinks(t *testing.T) {
	root, sub, _, durable, home := world(t)
	target := filepath.Join(root, "real.txt")
	if err := os.WriteFile(target, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A link from a subdirectory (an allowed place) INTO the root: refused.
	into := filepath.Join(sub, "link.txt")
	if err := os.Symlink(target, into); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	// A link from the root to somewhere durable: allowed, the file lives there.
	out := filepath.Join(root, "out.txt")
	elsewhere := filepath.Join(durable, "m.txt")
	if err := os.WriteFile(elsewhere, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, out); err != nil {
		t.Fatal(err)
	}
	// A link to the root DIRECTORY, then a file below it.
	dirlink := filepath.Join(durable, "sp")
	if err := os.Symlink(root, dirlink); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, cmd string
		want      bool
	}{
		{"link into the root", "git commit -F " + into, true},
		{"link out of the root", "git commit -F " + out, false},
		{"directory link to the root", "git commit -F " + dirlink + "/m.txt", true},
		{"dot dot after a directory link", "git commit -F " + dirlink + "/agent-a/../m.txt", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Check(c.cmd, durable, home).Found(); got != c.want {
				t.Fatalf("Check(%q) = %v, want %v", c.cmd, got, c.want)
			}
		})
	}
}

func TestInScratchRoot(t *testing.T) {
	for p, want := range map[string]bool{
		"/private/tmp/claude-501/a/b/scratchpad/m.txt":       true,
		"/private/tmp/claude-501/a/b/scratchpad/own/m.txt":   false,
		"/private/tmp/claude-501/a/b/scratchpad":             false,
		"/private/tmp/other/scratchpad/m.txt":                false,
		"/private/tmp/claude-501/a/b/scratchpadx/m.txt":      false,
		"/Users/u/Documents/VCS/GIT/localhost/r/.git/m.txt":  false,
		"/Users/u/Documents/VCS/GIT/localhost/scratchpad/m":  false,
		"/tmp/claude-1000/-home-u/uuid-1/scratchpad/msg.txt": true,
	} {
		if got := InScratchRoot(p); got != want {
			t.Errorf("InScratchRoot(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestStatements(t *testing.T) {
	got := statements(`a 'b c' "d \"e\"" f\ g ; h && i | j
k (l) m=n ''`)
	want := [][]string{{"a", "b c", `d "e"`, "f g"}, {"h"}, {"i"}, {"j"}, {"k"}, {"l"}, {"m=n", ""}}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if len(got[i]) != len(want[i]) {
			t.Fatalf("statement %d: got %q, want %q", i, got[i], want[i])
		}
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Fatalf("statement %d word %d: got %q, want %q", i, j, got[i][j], want[i][j])
			}
		}
	}
	// An unterminated quote must not loop or panic.
	for _, s := range []string{`a "b`, `a 'b`, `a \`, `'`, `"`} {
		statements(s)
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]bool{"A=1": true, "a_b2=x": true, "=x": false, "a-b=1": false, "x": false, "-F=1": false} {
		if got := isAssign(in); got != want {
			t.Errorf("isAssign(%q) = %v, want %v", in, got, want)
		}
	}
	if v, sep, ok := shortF("-Fx"); v != "x" || sep || !ok {
		t.Errorf("shortF(-Fx) = %q %v %v", v, sep, ok)
	}
	if v, sep, ok := shortF("-aF"); v != "" || !sep || !ok {
		t.Errorf("shortF(-aF) = %q %v %v", v, sep, ok)
	}
	if _, _, ok := shortF("-mFx"); ok {
		t.Error("shortF(-mFx): F is message text")
	}
	if _, _, ok := shortF("-a"); ok {
		t.Error("shortF(-a)")
	}
	if !valuedShort("-m") || !valuedShort("-am") || valuedShort("-mx") || valuedShort("-a") {
		t.Error("valuedShort")
	}
	if got := absolute("/d", "x"); got != "/d/x" {
		t.Errorf("absolute = %q", got)
	}
	if got := absolute("/d", "/x"); got != "/x" {
		t.Errorf("absolute = %q", got)
	}
	// resolve on a path whose directory does not exist falls back to the text.
	if got := resolve("/no/such/dir/../f"); got != "/no/such/f" {
		t.Errorf("resolve = %q", got)
	}
	if _, ok := expand("", "/h"); ok {
		t.Error("expand of an empty path")
	}
}
