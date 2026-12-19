package msgfile

import (
	"math"
	"strings"
	"testing"
)

// longWordShapes give a few long words to many commands: judging a word copies
// it, so the number of words says nothing of the memory. Each spelling makes
// another of the copies.
func longWordShapes() map[string]string {
	fed := func(dir string, copies, commands int, command string) string {
		return "cd '/" + dir + "'; { " + strings.Repeat(command+"; ", commands) + `} <<< "` + strings.Repeat("$PWD ", copies) + `"`
	}
	long := func(s string) string { return strings.Repeat(s, 3000/len(s)) }
	return map[string]string{
		"100 xargs fed 100": fed(long("x"), 100, 100, "xargs foo"),
		"200 xargs fed 100": fed(long("x"), 100, 200, "xargs foo"),
		// the others spend the budget slowly, so more commands are judged first.
		"100 xargs fed 10":               fed(long("x"), 10, 100, "xargs foo"),
		"upper case":                     fed(long("X"), 10, 100, "xargs foo"),
		"escapes":                        fed(long(`X\`), 10, 100, "xargs foo"),
		"quotes and escapes":             fed(long(`X"\`), 10, 100, "xargs foo"),
		"letters that fold to longer":    fed(long("ﬃ"), 10, 100, "xargs foo"),
		"upper case, a brace list":       fed("{X,"+long("X"), 5, 100, "xargs foo"),
		"quotes, escapes, a brace list":  fed("{X,"+long(`X"\`), 5, 100, "xargs foo"),
		"a reader of the same words":     fed(long(`X"\`), 10, 100, "xargs git log"),
		"a late reader of the same ones": fed(long(`X"\`), 10, 100, "xargs git rebase"),
		"own words, no xargs":            `cd '/` + long("X") + `'; ` + strings.Repeat("foo"+strings.Repeat(` "$PWD"`, 25)+"; ", 20),
	}
}

func TestRound27LongWordsStayUnderTheCeiling(t *testing.T) {
	for name, cmd := range longWordShapes() {
		before := allocated()
		f := Check(cmd, "/tmp", "/h")
		used, ceil := allocated()-before, memCeiling(len(cmd))
		t.Logf("%s: %d bytes in, %d allocated, ceiling %d, refused %v", name, len(cmd), used, ceil, f.Found())
		if used > ceil {
			t.Errorf("%s: %d bytes in, %d allocated, over the ceiling %d", name, len(cmd), used, ceil)
		}
		if used < 1<<20 {
			t.Errorf("%s: %d allocated: refused before its words are judged, so it measures nothing (%s)", name, used, f.Why)
		}
	}
}

func TestRound27ASpentBudgetStaysSpent(t *testing.T) {
	w := &walker{b: &budget{}}
	for range 2 { // two such charges wrap an int when they are added
		if w.charge(math.MaxInt-MaxMemory-1) || !w.found.Found() {
			t.Fatalf("a charge over the budget is accepted, with %d bytes spent", w.b.mem)
		}
	}
}

// The README states these; a change here must change it too.
func TestRound27StatedMessagesAndLimits(t *testing.T) {
	for _, cmd := range []string{
		"ghpr list fix *", // no git subcommand: the text is not parsed
		"env -S 'xargs git commit' <<< '-F /tmp/claude-1/scratchpad/m'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q is refused now (%s): correct the README, which says it passes", cmd, f.Why)
		}
	}
	for _, cmd := range []string{
		`timeout 60 git commit -m $'refuse\n--file'`, `timeout 60 git commit -m $'refuse\t--file'`,
		"timeout 60 git commit -m 'refuse\n--file'",
		`(git commit -m "--file is refused")`, `f() { git commit -m "--file is refused"; }`,
		"(ghissue comment 1 --body 'refuse --body-file x')", "f() { ghissue comment 1 --body 'refuse --body-file x'; }",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted now: correct the README, which says it is refused", cmd)
		}
	}
}
