package msgfile

import (
	"strings"
	"testing"
	"time"
)

// ⛔ The pre-check ran before every bound and walked back over every preceding
// letter at each "sh": 22 s of CPU at 512 KiB. It is one linear pass now; the
// steps are counted (independent of load) and the time has a generous bound.
func TestPrecheckIsLinear(t *testing.T) {
	steps := 0
	onBack = func() { steps++ }
	defer func() { onBack = func() {} }()

	for _, shape := range []string{"sh", "ash", "xsh ", "shsh", "sh-"} {
		steps = 0
		in := strings.Repeat(shape, 512<<10/len(shape))
		start := time.Now()
		mayInvolve(in)
		if el := time.Since(start); el > time.Second {
			t.Errorf("%q x N: %v for %d bytes, want under 1s", shape, el, len(in))
		}
		// at most three steps back per occurrence of the two-letter needle.
		if limit := 3 * (len(in)/len(shape) + 1) * strings.Count(shape, "sh"); steps > limit {
			t.Errorf("%q x N: %d steps for %d bytes, want at most %d", shape, steps, len(in), limit)
		}
	}
	// a long run of letters, with one shell name at the end: still found.
	if !mayInvolve(strings.Repeat("a", 512<<10) + " bash") {
		t.Error("a shell after a long run of letters was dismissed")
	}
	if !mayInvolve("BASH -c x") {
		t.Error("an upper-case shell name was dismissed")
	}
}

// ⛔ Whatever the pre-check dismisses, the full walk finds nothing in: checked
// on every sequence of up to four words from a list of the words that matter.
func TestPrecheckNeverDismissesWhatTheWalkFinds(t *testing.T) {
	root, _, _, _, home := world(t)
	words := []string{"git", "commit", "tag", "-F", "-c", "-ec", "sh", "BASH", "zsh", "eval", "trap",
		"--file=" + root + "/m.txt", root + "/m.txt", "'git commit -F " + root + "/m.txt'", "--", "env", "-S", "&&", ";"}
	var walk func(prefix []string, depth int)
	walk = func(prefix []string, depth int) {
		if len(prefix) > 0 {
			cmd := strings.Join(prefix, " ")
			if !mayInvolve(cmd) {
				b := &budget{deadline: time.Now().Add(MaxTime)}
				// text no dialect parses is refused by the walk; the pre-check
				// leaves it to the shell, which rejects it too.
				// an option of commit or tag that is not theirs is refused by the
				// walk and cannot name a message file (no F, no "fi" in the text),
				// so the pre-check leaves it to git, which rejects it too.
				if f := check(cmd, "/", home, b, 0); f.Found() && !strings.Contains(f.String(), "is not shell this check can read") &&
					!strings.Contains(f.String(), "short option of git") {
					t.Fatalf("dismissed by the pre-check but the walk finds: %q -> %s", cmd, f.String())
				}
			}
		}
		if depth == 0 {
			return
		}
		for _, w := range words {
			walk(append(prefix[:len(prefix):len(prefix)], w), depth-1)
		}
	}
	walk(nil, 4)
}

// hasWord finds a command word, at either end of the text or between others,
// and not inside a longer name.
func TestHasWord(t *testing.T) {
	for _, c := range []struct {
		t, w string
		want bool
	}{
		{"sh", "sh", true}, {"sh x", "sh", true}, {"x sh", "sh", true}, {"x;sh;y", "sh", true},
		{"bash", "sh", true}, {"tcsh -c", "sh", true}, {"fish", "sh", true},
		{"push", "sh", false}, {"mash x", "sh", false}, {"script.sh", "sh", false},
		{"sh-lint", "sh", false}, {"xbash", "sh", false}, {"", "sh", false}, {"abc", "sh", false},
		{"eval x", "eval", true}, {"x eval", "eval", true}, {"evaluate", "eval", false},
		{"retrap", "trap", false}, {"trap", "trap", true}, {"a trap", "trap", true},
		{"push sh", "sh", true}, {"pushsh", "sh", false},
	} {
		if got := hasWord(c.t, c.w); got != c.want {
			t.Errorf("hasWord(%q, %q) = %v, want %v", c.t, c.w, got, c.want)
		}
	}
}

// ⛔ A command over MaxCommand that may run a shell is refused, never parsed:
// the parse peaked at 892 MiB near the hook's 2 MiB input cap.
func TestCommandOverTheCapIsRefused(t *testing.T) {
	_, _, _, _, home := world(t)
	big := "bash -c 'echo " + strings.Repeat("a", MaxCommand) + "'"
	if f := Check(big, "/", home); !f.Found() || !strings.Contains(f.Why, "a command over") {
		t.Errorf("a command over the cap that names a shell was not refused by the cap: %+v", f)
	}
	// a long command that cannot name a shell or a message file stays cheap and allowed.
	if f := Check("echo "+strings.Repeat("a", MaxCommand), "/", home); f.Found() {
		t.Errorf("a long harmless command was refused: %s", f.String())
	}
	start := time.Now()
	Check("sh -c 'x"+strings.Repeat("y", 512<<10)+"'", "/", home)
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("a 512 KiB command took %v", el)
	}
}

// ⛔ Shell option shapes that hid the -c: an option name glued to its letter, a
// bash long option with one dash, a long option the table does not know with a
// value of its own. Each is refused when it hides a message file, and an
// innocent string stays allowed.
func TestShellSpellingsThatHidTheCommandString(t *testing.T) {
	root, _, _, durable, home := world(t)
	in := "'git commit -F " + root + "/m.txt'"
	refused := map[string]string{}
	for i, pre := range []string{
		"zsh -oemulate -c", "zsh -ooption -c", "bash -ooption -c", "ksh -ooption -c",
		"bash -rcfile f -c", "bash -init-file f -c", "bash -rcfile f -ec", "bash -norc -c",
		"bash -posix -c", "bash -login -c", "bash --foo bar -c", "bash --foo=bar -c",
		"zsh --emulate sh -c", "zsh --emulate=sh -c", "bash --rcfile f -c",
		"bash -O extglob -c", "bash -eo pipefail -c", "bash -ooption -ec",
		"BASH -c", "Zsh -c", "/bin/SH -c",
	} {
		refused["spelling "+pre+string(rune('a'+i))] = pre + " " + in
	}
	run(t, durable, home, refused, true)

	run(t, durable, home, map[string]string{
		"glued o, harmless":    "bash -ooption -c 'echo hi'",
		"one dash long":        "bash -rcfile f -c 'echo hi'",
		"unknown long":         "bash --foo bar -c 'echo hi'",
		"emulate":              "zsh --emulate sh -c 'echo hi'",
		"upper-case, harmless": "BASH -c 'echo hi'",
		"script with c arg":    "bash script.sh -c",
	}, false)

	// a --version after the string is the script's $0, not a request for help.
	run(t, durable, home, map[string]string{
		"version as $0": "bash -c " + in + " --version",
	}, true)
}

// ⛔ Wrapper option clusters that take a value: the value is not the command,
// and an env string that begins with an env option is read as env's arguments.
func TestWrapperClustersWithAValue(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"env -iS":            "env -iS 'git commit -F " + f + "'",
		"env -iu":            "env -iu X git commit -F " + f,
		"env -iC":            "env -iC /tmp git commit -F " + f,
		"env -iPpath":        "env -iP /usr/bin git commit -F " + f,
		"env -S with -i":     "env -S '-i git commit -F " + f + "'",
		"env -S with assign": "env -S 'A=1 git commit -F " + f + "'",
		"sudo -Eu":           "sudo -Eu root git commit -F " + f,
		"caffeinate -it":     "caffeinate -it 5 git commit -F " + f,
		"xargs -tI":          "xargs -tI X git commit -F " + f,
		"xargs -J":           "xargs -J X git commit -F " + f,
		"time -o":            "command time -o out git commit -F " + f,
		"arch -arch":         "arch -arch arm64 git commit -F " + f,
		"nice -n":            "nice -n 5 git commit -F " + f,
	}, true)
	run(t, durable, home, map[string]string{
		"env -iu, harmless":  "env -iu X echo hi",
		"sudo -Eu, harmless": "sudo -Eu root echo hi",
	}, false)
}
