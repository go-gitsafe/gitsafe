package msgfile

import "testing"

// ⛔ The pre-check is the point of the start-up work: a command that cannot name a
// message file costs next to nothing, while the same text with a trigger builds
// the parser.
func TestPlainCommandIsNotParsed(t *testing.T) {
	_, _, _, durable, home := world(t)
	plain := testing.AllocsPerRun(20, func() { Check("ls -la && git status", durable, home) })
	parsed := testing.AllocsPerRun(20, func() { Check("git commit -F "+durable+"/m.txt", durable, home) })
	if plain > 5 || parsed < 10*plain+50 {
		t.Errorf("allocations: plain %v, with a trigger %v", plain, parsed)
	}
}

func TestHasWordNeedsAWholeWord(t *testing.T) {
	for name, tc := range map[string]struct {
		t, w string
		want bool
	}{
		"absent":     {"ls", "eval", false},
		"in push":    {"git push", "sh", false},
		"after mash": {"mash", "sh", false},
		"alone":      {"sh", "sh", true},
		"after pipe": {"echo | sh", "sh", true},
		"later":      {"push; eval x", "eval", true},
		"lint name":  {"sh-lint", "sh", false},
	} {
		if got := hasWord(tc.t, tc.w); got != tc.want {
			t.Errorf("%s: hasWord(%q, %q) = %v", name, tc.t, tc.w, got)
		}
	}
}

func TestFindingStringNamesThePath(t *testing.T) {
	if got := (Finding{Match: "m", Path: "/p", Why: "w"}).String(); got != "m -> /p: w" {
		t.Errorf("String = %q", got)
	}
	if got := (Finding{Match: "m", Why: "w"}).String(); got != "m: w" {
		t.Errorf("String = %q", got)
	}
}

// Only commit and tag read a message file named by -F: another git subcommand
// is not judged (a stated limit).
func TestOtherGitSubcommandsAreNotJudged(t *testing.T) {
	root, _, _, durable, home := world(t)
	run(t, durable, home, map[string]string{
		"log, commit":   "git log --file=" + root + "/m.txt; git commit -m x",
		"log -F":        "git log -F " + root + "/m.txt",
		"log --file":    "git log --file=" + root + "/m.txt",
		"no subcommand": "git --file=" + root + "/m.txt",
	}, false)
	// round 19: merge and notes read a message file too (the allowlist names them).
	run(t, durable, home, map[string]string{
		"merge -F":      "git merge -F " + root + "/m.txt topic",
		"merge, commit": "git merge -F " + root + "/m.txt topic && git commit -m x",
		"notes, tag":    "git notes add --file " + root + "/m.txt; git tag -a v1 -m x",
		"notes -F":      "git notes add -F " + root + "/m.txt",
		"notes --file":  "git notes add --file " + root + "/m.txt",
	}, true)
}
