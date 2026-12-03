package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The real implementations, kept by TestMain before it stubs the variables.
var (
	defaultGuardedHooksDir func() string
	defaultHooksPathReader func(string) (string, bool)
)

// TestMain makes git "read" the guarded hooks directory in every scope, so the
// older tests do not depend on the machine's own core.hooksPath (a CI runner
// has none). The tests of the refusal itself set their own.
func TestMain(m *testing.M) {
	defaultGuardedHooksDir, defaultHooksPathReader = guardedHooksDir, hooksPathReader
	guardedHooksDir = func() string { return "/g" }
	hooksPathReader = func(string) (string, bool) { return "/g", true }
	os.Exit(m.Run())
}

func TestNoVerifyIsRefusedAndOtherFlagsAreNot(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"--no-verify", "origin", "main"}, true},
		{[]string{"origin", "main", "--no-verify"}, true},
		{[]string{"--no-veri", "origin"}, true},
		{[]string{"--no-verif", "origin"}, true},
		{[]string{"--no-ver", "origin"}, false}, // ambiguous with --no-verbose: git rejects it
		{[]string{"--no-verifyx", "origin"}, false},
		{[]string{"-u", "origin", "main"}, false},
		{[]string{"--verify", "origin"}, false},
		{[]string{"--", "--no-verify"}, false},
		{nil, false},
	} {
		if got := noVerify(c.args); got != c.want {
			t.Errorf("noVerify(%v) = %v, want %v", c.args, got, c.want)
		}
	}
}

func fakeHooks(t *testing.T, vals map[string]string) {
	t.Helper()
	old := hooksPathReader
	hooksPathReader = func(scope string) (string, bool) { v, ok := vals[scope]; return v, ok }
	t.Cleanup(func() { hooksPathReader = old })
}

func TestHooksPathProblem(t *testing.T) {
	const g = "/home/u/.config/git/hooks"
	for _, c := range []struct {
		name string
		vals map[string]string
		bad  string // "" = accepted, else a word of the reason
	}{
		{"global guarded", map[string]string{"global": g, "": g}, ""},
		{"trailing slash", map[string]string{"global": g + "/", "": g + "/"}, ""},
		{"global elsewhere", map[string]string{"global": "/tmp/h", "": "/tmp/h"}, "global"},
		{"per-repo override", map[string]string{"global": g, "local": ".githooks", "": ".githooks"}, "local"},
		{"per-repo same dir", map[string]string{"global": g, "local": g, "": g}, ""},
		{"unset everywhere", map[string]string{}, "not set"},
		{"effective differs only", map[string]string{"global": g, "": "/x"}, "not"},
	} {
		fakeHooks(t, c.vals)
		got := hooksPathProblem(g)
		if (c.bad == "") != (got == "") || (c.bad != "" && !strings.Contains(got, c.bad)) {
			t.Errorf("%s: problem %q, want %q", c.name, got, c.bad)
		}
	}
	// "." == "." would pass every comparison: only the empty-dir check refuses.
	fakeHooks(t, map[string]string{"global": ".", "": "."})
	if hooksPathProblem("") == "" {
		t.Error("an unknown guarded dir was accepted")
	}
}

func TestAnUnknownHomeDirectoryIsNeverAMatch(t *testing.T) {
	old := userHomeDir
	t.Cleanup(func() { userHomeDir = old })
	userHomeDir = func() (string, error) { return "/home/u", nil }
	if got := defaultGuardedHooksDir(); got != "/home/u/.config/git/hooks" {
		t.Errorf("guardedHooksDir = %q", got)
	}
	if !samePath("~/.config/git/hooks", "/home/u/.config/git/hooks") {
		t.Error("~ was not expanded")
	}
	userHomeDir = func() (string, error) { return "", errors.New("no home") }
	if got := defaultGuardedHooksDir(); got != "" {
		t.Errorf("guardedHooksDir with no home = %q, want empty", got)
	}
	// Without the error check, "~/x" would become "/x" and match this.
	if samePath("~/x", "/x") || samePath("~/x", "~/x") || samePath("~/x", "x") {
		t.Error("a ~ path matched although the home directory is unknown")
	}
}

// TestTheRealReaderAsksGit drives defaultHooksPathReader against real git
// configuration files, so that "unset" and "set" are told apart by git itself.
func TestTheRealReaderAsksGit(t *testing.T) {
	dir := t.TempDir()
	global := dir + "/gitconfig"
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(dir)
	for _, scope := range []string{"", "global", "local"} {
		if v, ok := defaultHooksPathReader(scope); ok || v != "" {
			t.Errorf("unset, scope %q: got %q, %v", scope, v, ok)
		}
	}
	if err := os.WriteFile(global, []byte("[core]\n\thooksPath = /g\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"", "global"} {
		if v, ok := defaultHooksPathReader(scope); !ok || v != "/g" {
			t.Errorf("global set, scope %q: got %q, %v", scope, v, ok)
		}
	}
	if v, ok := defaultHooksPathReader("local"); ok || v != "" {
		t.Errorf("global only, scope local: got %q, %v", v, ok)
	}
	if out, err := exec.Command("git", "config", "--local", "core.hooksPath", "").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	if v, ok := defaultHooksPathReader("local"); ok || v != "" {
		t.Errorf("empty value must read as unset: got %q, %v", v, ok)
	}
}

// inEmptyRepo runs a gitpush with a repository that has no remote, so that
// a push that got past the hook refusals stops harmlessly at "cannot read the
// URL", and returns what it said on stderr.
func inEmptyRepo(t *testing.T, args ...string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(dir)
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	code := run(args, os.Stdout, f)
	b, _ := os.ReadFile(f.Name())
	return code, string(b)
}

func TestRunRefusesNoVerifyBeforeAnythingElse(t *testing.T) {
	fakeHooks(t, map[string]string{"global": "/g", "": "/g"})
	old := guardedHooksDir
	guardedHooksDir = func() string { return "/g" }
	t.Cleanup(func() { guardedHooksDir = old })
	code, said := inEmptyRepo(t, "--no-verify", "origin", "main")
	if code != 1 || !strings.Contains(said, "--no-verify") {
		t.Fatalf("code %d, said %q", code, said)
	}
	code, said = inEmptyRepo(t, "origin", "main")
	if code != 1 || strings.Contains(said, "--no-verify") || !strings.Contains(said, "cannot read the URL") {
		t.Fatalf("a push without the flag was judged as one with it, or stopped elsewhere: code %d, said %q", code, said)
	}
}

func TestRunRefusesAForeignHooksPath(t *testing.T) {
	old := guardedHooksDir
	guardedHooksDir = func() string { return "/g" }
	t.Cleanup(func() { guardedHooksDir = old })
	fakeHooks(t, map[string]string{"global": "/g", "local": "/elsewhere", "": "/elsewhere"})
	code, said := inEmptyRepo(t, "origin", "main")
	if code != 1 || !strings.Contains(said, "core.hooksPath") {
		t.Fatalf("code %d, said %q", code, said)
	}
}
