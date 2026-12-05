package msgfile

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ⛔ A shell's command string is read wherever the options put it, and refused
// when it cannot be located: `-ce`, `-c -e`, `-cx`, `-o val -c`, `--`.
func TestShellCommandStringIsFoundAmongItsOptions(t *testing.T) {
	root, _, _, durable, home := world(t)
	in := "'git commit -F " + root + "/m.txt'"
	refused := map[string]string{}
	for i, pre := range []string{
		"bash -ce", "bash -c -e", "sh -cx", "zsh -ec", "dash -xc", "bash -o pipefail -c", "bash +o posix -c",
		"bash -eo pipefail -c", "bash -c --", "bash --norc -c", "bash -l -c", "sh -c -x", "env sh -ce",
		"bash -O extglob -c", "fish -c", "tcsh -c", "csh -fc",
	} {
		refused["option order "+pre+string(rune('a'+i))] = pre + " " + in
	}
	run(t, durable, home, refused, true)

	run(t, durable, home, map[string]string{
		"c without a string":     "bash -c",
		"c then only options":    "bash -c -e",
		"cluster, no string":     "sh -cx",
		"option value, no c str": "bash -o pipefail -c",
	}, true)
	run(t, durable, home, map[string]string{
		"c with a harmless string":  "bash -ce 'echo hi'",
		"o value then c":            "bash -o pipefail -c 'echo hi'",
		"string with positionals":   "sh -c 'echo $0' name",
		"c in a long name":          "bash --norc script.sh",
		"plus c is not a c option":  "bash +c script.sh",
		"script, string-like name":  "sh -e script.sh",
		"option cluster and script": "bash -ex script.sh",
	}, false)
}

// ⛔ `eval --`, `trap`, `env -S` and the env options that take a value carry
// text or a command the walk has to reach.
func TestEvalTrapAndEnvSplitAreRead(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"eval --":                         "eval -- 'git commit -F " + f + "'",
		"trap":                            "trap 'git commit -F " + f + "' EXIT",
		"trap --":                         "trap -- 'git commit -F " + f + "' EXIT INT",
		"env -S":                          "env -S 'git commit -F " + f + "'",
		"env -S attached":                 "env -S'git commit -F " + f + "'",
		"env --split-string":              "env --split-string 'git commit -F " + f + "'",
		"env --split-string=":             "env --split-string='git commit -F " + f + "'",
		"env -S then words":               "env -i -S 'git commit' -F " + f,
		"env -P value":                    "env -P /usr/bin git commit -F " + f,
		"env dash":                        "env - git commit -F " + f,
		"env -a value":                    "env -a x git commit -F " + f,
		"env --argv0 value":               "env --argv0 x git commit -F " + f,
		"env --default-search-path value": "env --default-search-path /usr/bin git commit -F " + f,
		"xcrun":                           "xcrun git commit -F " + f,
		"xcrun --sdk":                     "xcrun --sdk macosx git commit -F " + f,
		"arch":                            "arch -arm64 git commit -F " + f,
		"caffeinate":                      "caffeinate -i git commit -F " + f,
		"caffeinate -t":                   "caffeinate -t 5 git commit -F " + f,
	}, true)
	run(t, durable, home, map[string]string{
		"eval --, harmless": "eval -- 'echo hi'",
		"eval alone":        "eval",
		"eval --, alone":    "eval --",
		"trap reset":        "trap - EXIT",
		"trap list":         "trap -l",
		"trap, harmless":    "trap 'echo bye' EXIT",
		"trap alone":        "trap",
		"env -S harmless":   "env -S 'echo hi'",
		"env -S alone":      "env -S",
	}, false)
}

// ⛔ `source` and `.` are NOT refused: activating a virtual environment or
// loading the cargo or nvm environment is a normal command, and running the same
// file as `bash file` is not read either. It is a stated limit, with every shell
// that reads a script the guard cannot see.
func TestSourceAndDotAreAllowed(t *testing.T) {
	_, _, _, durable, home := world(t)
	run(t, durable, home, map[string]string{
		"source":        "source f",
		"dot":           ". f",
		"venv":          ". .venv/bin/activate && python -m pytest",
		"cargo":         ". \"$HOME/.cargo/env\"",
		"nvm":           "source ~/.nvm/nvm.sh && nvm use 20",
		"guarded":       "[ -f x ] && . ./x",
		"source in sub": "(source f; echo ok)",
	}, false)
}

// ⛔ The leaked goroutine of resolveWithin read the global resolver while a test
// restored it: the race detector failed CI. The resolver is read before the
// goroutine starts.
func TestResolveWithinReadsTheResolverBeforeItStartsAGoroutine(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	orig := resolveFn
	resolveFn = func(p string) string {
		started <- struct{}{}
		<-block
		return p
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		resolveWithin("/x", time.Now().Add(20*time.Millisecond))
	}()
	<-started
	wg.Wait()        // resolveWithin has given up: the goroutine is still blocked
	resolveFn = orig // the write the old code raced with
	close(block)
	if got, ok := resolveWithin(os.TempDir(), time.Now().Add(MaxTime)); !ok || got == "" {
		t.Errorf("the restored resolver gave %q, %v", got, ok)
	}
}

// The parser stays out of the commands that cannot name a message file.
func TestMayInvolveSkipsPlainCommandsAndParsesTheRest(t *testing.T) {
	no := []string{
		"ls -la", "git status", "git push origin main", "go test ./...", "echo hello",
		"cat file.txt", "git log --oneline", "make -j8 all", "ghget repos/o/r",
		"git add -A && git diff", "python script.sh", "git commit -m 'update docs'",
	}
	for _, c := range no {
		if mayInvolve(c) {
			t.Errorf("mayInvolve(%q) = true, want false", c)
		}
	}
	yes := []string{
		"git commit -F m", "git commit -aF m", "git tag -F m v1", "git commit --file m", "git commit --fi=m",
		"git commit --f\"i\"le m", "git commit --f\\ile m", "git commit --{file,x}=m", "ghpr o/r create --body-file b",
		"ghrel x --notes-file n", "ghpr o/r create -body-file b", "bash", "echo x | sh", "/bin/zsh -c 'x'",
		"eval x", "trap x EXIT", "git 'com'mit -F m", "FOO=1 fish -c x", "(ksh)", "echo a;bash",
	}
	for _, c := range yes {
		if !mayInvolve(c) {
			t.Errorf("mayInvolve(%q) = false, want true", c)
		}
	}
}

// A scan tells a message file in the shared root from a refusal to guess.
func TestFindingSaysItsCause(t *testing.T) {
	root, _, _, durable, home := world(t)
	hit := Check("git commit -F "+root+"/m.txt", durable, home)
	if !hit.Hit() || hit.String() == "" {
		t.Errorf("a message file in the root: Hit = %v, %q", hit.Hit(), hit.String())
	}
	guess := Check("bash", durable, home)
	if !guess.Found() || guess.Hit() {
		t.Errorf("a shell reading stdin is a refusal to guess, not a hit: %+v", guess)
	}
	if !strings.Contains(guess.String(), "shell") {
		t.Errorf("String = %q, want the reason", guess.String())
	}
	if (Finding{}).Hit() {
		t.Error("no finding is not a hit")
	}
}
