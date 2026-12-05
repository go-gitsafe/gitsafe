package msgfile

import (
	"strings"
	"testing"
	"time"
)

// run checks every case in the durable directory (not the scratchpad), so a
// relative path never lands in the root by accident, and wants refuse for each.
func run(t *testing.T, cwd, home string, cases map[string]string, refuse bool) {
	t.Helper()
	for name, cmd := range cases {
		if got := Check(cmd, cwd, home).Found(); got != refuse {
			t.Errorf("%s: Check(%q) refused = %v, want %v", name, cmd, got, refuse)
		}
	}
}

// ⛔ An apostrophe in a comment or a heredoc body opened a string that swallowed
// every later statement, so the `git commit -F` after it was never read.
func TestCommentAndHeredocDoNotSwallowWhatFollows(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"comment":              "# don't forget\ngit commit -F " + f,
		"comment after words":  "echo a # it's\ngit commit -F " + f,
		"quoted heredoc":       "cat > n <<'EOF'\nit's done\nEOF\ngit commit -F " + f,
		"unquoted heredoc":     "cat > n <<EOF\nsay \"hi\nEOF\ngit commit -F " + f,
		"dash heredoc":         "cat > n <<-EOF\n\tit's\n\tEOF\ngit commit -F " + f,
		"two heredocs":         "cat <<A; cat <<B\n'a\nA\n\"b\nB\ngit commit -F " + f,
		"heredoc line command": "cat <<EOF | git commit -F " + f + "\nbody's\nEOF",
		"here-string":          "cat <<< \"it's\"; git commit -F " + f,
		"hash inside a word":   "git commit -m x#y -F " + f,
		"after the delimiter":  "cat <<EOF\nEOFX\nEOF\ngit commit -F " + f,
	}, true)
	run(t, durable, home, map[string]string{
		"commented out":          "# git commit -F " + f,
		"quoted heredoc text":    "cat <<'EOF'\ngit commit -F " + f + "\nEOF",
		"unquoted heredoc text":  "cat <<EOF\ngit commit -F " + f + "\nEOF",
		"dash heredoc text":      "cat <<-EOF\n\tgit commit -F " + f + "\n\tEOF",
		"unterminated heredoc":   "cat <<EOF\ngit commit -F " + f,
		"text, not delimiter":    "cat <<EOF\nEOFX\ngit commit -F " + f + "\nEOF",
		"bare here-string":       "cat <<< git commit -F " + f,
		"empty delimiter":        "echo <<",
		"comment, then own file": "# it's\ngit commit -F " + durable + "/.git/m.txt",
	}, false)
}

// ⛔ A command substitution runs its command: `out="$(git commit -F f 2>&1)"`.
func TestSubstitutionsAreRead(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"quoted":            `out="$(git commit -F ` + f + ` 2>&1)"`,
		"unquoted":          `out=$(git commit -F ` + f + ` 2>&1)`,
		"backticks":         "echo `git commit -F " + f + "`",
		"quoted backticks":  "echo \"`git commit -F " + f + "`\"",
		"nested":            `echo $(echo $(git commit -F ` + f + `))`,
		"with a quote":      `echo $(echo "a)" && git commit -F ` + f + `)`,
		"unterminated":      `echo $(git commit -F ` + f,
		"unterminated tick": "echo `git commit -F " + f,
		"heredoc body":      "cat <<EOF\n$(git commit -F " + f + ")\nEOF",
		"heredoc backtick":  "cat <<EOF\n`git commit -F " + f + "`\nEOF",
		"after an escape":   `echo \$x $(git commit -F ` + f + `)`,
	}, true)
	run(t, durable, home, map[string]string{
		"single quoted":      `echo '$(git commit -F ` + f + `)'`,
		"quoted heredoc":     "cat <<'EOF'\n$(git commit -F " + f + ")\nEOF",
		"escaped in heredoc": "cat <<EOF\n\\$(git commit -F " + f + ")\nEOF",
		"own file":           `out=$(git commit -F ` + durable + `/.git/m.txt)`,
	}, false)
	// the substitution runs where the shell is.
	if !Check("cd "+root+" && echo $(git commit -F m.txt)", durable, home).Found() {
		t.Error("a relative path in a substitution is judged against the current directory")
	}
	if !Check("echo $(git commit -F m.txt)", root, home).Found() {
		t.Error("a relative path in a substitution, in the root")
	}
}

// ⛔ `2>&1` has an `&`, which split the command and hid the -F after it.
func TestRedirectionsDoNotSplitTheCommand(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"2>&1":               "git commit -q 2>&1 -F " + f,
		">&2":                "git commit >&2 -F " + f,
		"<&3":                "git commit <&3 -F " + f,
		"&>":                 "git commit &>/dev/null -F " + f,
		">|":                 "git commit >|/dev/null -F " + f,
		"leading":            ">/dev/null git commit -F " + f,
		"leading spaced":     "2> /dev/null git commit -F " + f,
		"background then":    "sleep 1 & git commit -F " + f,
		"and then":           "true && git commit -F " + f,
		"redirect then and":  "true 2>&1 && git commit -F " + f,
		"pipe then":          "true | git commit -F " + f,
		"pipe and redirect":  "true |& git commit -F " + f,
		"after redirect &":   "echo x >f & git commit -F " + f,
		"redirect then semi": "echo x 2>&1; git commit -F " + f,
	}, true)
}

func TestEvalAndShellDashC(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"eval words":  "eval git commit -F " + f,
		"eval string": `eval "git commit -F ` + f + `"`,
		"bash -c":     "bash -c 'git commit -F " + f + "'",
		"sh -c":       `sh -c "git commit -F ` + f + `"`,
		"zsh -lc":     "zsh -lc 'git commit -F " + f + "'",
		"-c later":    "bash -x -c 'git commit -F " + f + "'",
		"nested":      `bash -c "eval git commit -F ` + f + `"`,
		"env bash":    "env X=1 bash -c 'git commit -F " + f + "'",
	}, true)
	run(t, durable, home, map[string]string{
		"own file":    "bash -c 'git commit -F " + durable + "/.git/m.txt'",
		"a script":    "bash " + f,
		"bash alone":  "bash",
		"-c no text":  "bash -c",
		"long option": "bash --norc " + f,
		"eval alone":  "eval",
	}, false)
}

func TestPopdAndTildePlus(t *testing.T) {
	root, _, _, durable, home := world(t)
	run(t, root, home, map[string]string{
		"popd back":       "pushd " + durable + " && popd && git commit -F m.txt",
		"~+":              "git commit -F ~+/m.txt",
		"~+ alone":        "git -C ~+ commit -F m.txt",
		"~+ after cd":     "cd " + root + " && git commit -F ~+/m.txt",
		"popd, then more": "pushd " + durable + " && pushd " + root + " && popd && popd && git commit -F m.txt",
	}, true)
	run(t, root, home, map[string]string{
		"pushd stays":    "pushd " + durable + " && git commit -F m.txt",
		"~+ after pushd": "pushd " + durable + " && git commit -F ~+/m.txt",
		"popd, empty":    "popd && cd " + durable + " && git commit -F m.txt",
		"~- unknown":     "git commit -F ~-/m.txt",
		"~+x is a name":  "git commit -F ~+x/m.txt",
	}, false)
	if got, ok := expandIn("~+", "/h", ""); ok || got != "" {
		t.Error("~+ with no known directory")
	}
	if got, ok := expandIn("~+/a", "/h", "/d"); !ok || got != "/d/a" {
		t.Errorf("~+/a = %q %v", got, ok)
	}
}

func TestMoreWrappers(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"timeout --signal":     "timeout --signal KILL 30 git commit -F " + f,
		"timeout --signal=":    "timeout --signal=KILL 30 git commit -F " + f,
		"timeout --kill-after": "timeout --kill-after 5 30 git commit -F " + f,
		"timeout -k":           "timeout -k 5 30 git commit -F " + f,
		"exec -a":              "exec -a g git commit -F " + f,
		"exec -c":              "exec -c git commit -F " + f,
		"stdbuf -oL":           "stdbuf -oL git commit -F " + f,
		"stdbuf -o L":          "stdbuf -o L -e0 git commit -F " + f,
		"stdbuf --output":      "stdbuf --output L git commit -F " + f,
		"xargs":                "echo x | xargs git commit -F " + f + " -m",
		"xargs -n":             "xargs -n 1 git commit -F " + f,
		"xargs --max-args":     "xargs --max-args 1 git commit -F " + f,
		"xargs -I":             "xargs -I{} git commit -F " + f,
		"xargs -0":             "xargs -0 git commit -F " + f,
		"noglob":               "noglob git commit -F " + f,
		"nocorrect":            "nocorrect git commit -F " + f,
		"env --chdir":          "env --chdir " + durable + " git commit -F " + f,
	}, true)
	run(t, durable, home, map[string]string{
		"timeout, own": "timeout --signal KILL 30 git commit -F " + durable + "/.git/m.txt",
		"xargs, own":   "xargs -n 1 git commit -F " + durable + "/.git/m.txt",
	}, false)
	for _, c := range []struct{ w, o string }{
		{"env", "unset"}, {"env", "chdir"}, {"timeout", "signal"}, {"timeout", "kill-after"},
		{"stdbuf", "input"}, {"stdbuf", "output"}, {"stdbuf", "error"},
		{"xargs", "arg-file"}, {"xargs", "delimiter"}, {"xargs", "eof"}, {"xargs", "max-args"},
		{"xargs", "max-lines"}, {"xargs", "max-procs"}, {"xargs", "max-chars"}, {"xargs", "process-slot-var"},
	} {
		if !longSeparate(c.w, c.o) || longSeparate(c.w, c.o+"=x") {
			t.Errorf("longSeparate(%s, %s)", c.w, c.o)
		}
	}
	if longSeparate("timeout", "foreground") || longSeparate("nice", "signal") || longSeparate("xargs", "null") {
		t.Error("an option with no value")
	}
}

// ⛔ A command of 70 bytes took 18 s to judge: resolving a path through symbolic
// links costs far more than its length, and a hook that times out lets the
// command through. Above any bound the command is REFUSED.
func TestWorkIsBoundedAndFailsClosed(t *testing.T) {
	_, _, _, durable, home := world(t)
	own := durable + "/.git/m.txt"
	many := func(n int) string { return "git commit" + strings.Repeat(" -F "+own, n) }
	if Check(many(MaxResolves), durable, home).Found() {
		t.Errorf("%d files were refused", MaxResolves)
	}
	if got := Check(many(MaxResolves+1), durable, home); !got.Found() || !strings.Contains(got.Why, "split it") {
		t.Errorf("%d files: %+v", MaxResolves+1, got)
	}
	// the bound is for the whole command, nested text included.
	nested := strings.Repeat("echo $(git commit -F "+own+"); ", MaxResolves+1)
	if !Check(nested, durable, home).Found() {
		t.Error("substitutions escape the bound")
	}
	// total bytes of paths.
	p := durable + "/" + strings.Repeat("a", MaxPath-len(durable)-2)
	if Check("git commit"+strings.Repeat(" -F "+p, MaxBytes/MaxPath-1), durable, home).Found() {
		t.Error("paths within the byte bound were refused")
	}
	if got := Check("git commit"+strings.Repeat(" -F "+p, MaxBytes/MaxPath+1), durable, home); !got.Found() || !strings.Contains(got.Why, "bytes of paths") {
		t.Errorf("paths over the byte bound: %+v", got)
	}
	// nesting.
	deep := func(n int) string { return strings.Repeat("echo $(", n) + "true" + strings.Repeat(")", n) }
	if Check(deep(MaxDepth), durable, home).Found() {
		t.Errorf("%d levels were refused", MaxDepth)
	}
	if got := Check(deep(MaxDepth+1), durable, home); !got.Found() || !strings.Contains(got.Why, "nested") {
		t.Errorf("%d levels: %+v", MaxDepth+1, got)
	}
	evals := strings.Repeat("eval ", MaxDepth+1) + "true"
	if !Check(evals, durable, home).Found() {
		t.Error("eval chains escape the nesting bound")
	}
}

func TestDeadlineFailsClosed(t *testing.T) {
	_, _, _, durable, home := world(t)
	cmd := "git commit -F " + durable + "/.git/m.txt"
	// no time left: refused before resolving anything.
	b := &budget{deadline: time.Now().Add(-time.Second)}
	if got := check(cmd, durable, home, b, 0); !got.Found() || !strings.Contains(got.Why, "too long") {
		t.Errorf("no time left: %+v", got)
	}
	// a resolution that never ends is given up on.
	old := resolveFn
	t.Cleanup(func() { resolveFn = old })
	resolveFn = func(string) string { select {} }
	start := time.Now()
	b = &budget{deadline: time.Now().Add(50 * time.Millisecond)}
	if got := check(cmd, durable, home, b, 0); !got.Found() || !strings.Contains(got.Why, "too long") {
		t.Errorf("a resolution that blocks: %+v", got)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("gave up after %v", d)
	}
	resolveFn = old
	b = &budget{deadline: time.Now().Add(time.Minute)}
	if got := check(cmd, durable, home, b, 0); got.Found() {
		t.Errorf("with time: %+v", got)
	}
	// with no time left nothing is started: no goroutine, no channel, no timer.
	past := time.Now().Add(-time.Second)
	if n := testing.AllocsPerRun(50, func() { resolveWithin(durable, past) }); n != 0 {
		t.Errorf("resolveWithin with no time left allocates %v times", n)
	}
	// with no time left even an instant resolution is not taken: without the
	// guard the answer and the timer race, so ask many times.
	for i := 0; i < 200; i++ {
		if got, ok := resolveWithin(durable, time.Now().Add(-time.Second)); ok || got != "" {
			t.Fatal("resolved with no time left")
		}
	}
}

func TestSubstAtAndHeredocReaders(t *testing.T) {
	for _, c := range []struct {
		in         string
		i          int
		text       string
		last       int
		wantHeredc string
	}{
		{"$(a)", 0, "a", 3, ""},
		{"x $(a (b) 'c)' \"d)\" \\) e) f", 2, "a (b) 'c)' \"d)\" \\) e", 24, ""},
		{"`a\\`b` c", 0, "a\\`b", 5, ""},
		{"`a", 0, "a", 1, ""},
		{"$(a", 0, "a", 2, ""},
		{"$(", 0, "", 1, ""},
		{"$('a", 0, "'a", 3, ""},
	} {
		if text, last := substAt(c.in, c.i); text != c.text || last != c.last {
			t.Errorf("substAt(%q, %d) = %q, %d; want %q, %d", c.in, c.i, text, last, c.text, c.last)
		}
	}
	for _, c := range []struct {
		in      string
		delim   string
		dash    bool
		literal bool
		last    int
		ok      bool
	}{
		{"<<EOF\n", "EOF", false, false, 4, true},
		{"<<-EOF", "EOF", true, false, 5, true},
		{"<< 'E F'", "E F", false, true, 7, true},
		{`<<"EOF";`, "EOF", false, true, 6, true},
		{`<<\EOF `, "EOF", false, true, 5, true},
		{"<<", "", false, false, 1, false},
		{"<< ;", "", false, false, 2, false},
	} {
		h, last, ok := readHeredoc(c.in, 0)
		if h.delim != c.delim || h.dash != c.dash || h.literal != c.literal || last != c.last || ok != c.ok {
			t.Errorf("readHeredoc(%q) = %+v %d %v", c.in, h, last, ok)
		}
	}
	next, subs := skipBodies("a\nb $(x)\nEOF\nrest", 0, []heredoc{{delim: "EOF"}})
	if next != 13 || len(subs) != 1 || subs[0] != "x" {
		t.Errorf("skipBodies = %d %q", next, subs)
	}
	next, subs = skipBodies("a $(x)\nEOF\nrest", 0, []heredoc{{delim: "EOF", literal: true}})
	if next != 11 || len(subs) != 0 {
		t.Errorf("skipBodies literal = %d %q", next, subs)
	}
	next, _ = skipBodies("\tEOF\nrest", 0, []heredoc{{delim: "EOF", dash: true}})
	if next != 5 {
		t.Errorf("skipBodies dash = %d", next)
	}
	next, _ = skipBodies("\tEOF\nEOF\nrest", 0, []heredoc{{delim: "EOF"}})
	if next != 9 {
		t.Errorf("skipBodies no dash = %d", next)
	}
	if next, _ = skipBodies("never ends", 0, []heredoc{{delim: "EOF"}}); next != 10 {
		t.Errorf("skipBodies unterminated = %d", next)
	}
	if next, _ = skipBodies("A\na\nB\nb\nrest", 0, []heredoc{{delim: "A"}, {delim: "B"}}); next != 6 {
		t.Errorf("skipBodies two = %d", next)
	}
}
