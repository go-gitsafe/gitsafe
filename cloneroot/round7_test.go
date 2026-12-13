package cloneroot

import (
	"strings"
	"testing"
)

// Round 7 of #226: four ways past the guard, each a spelling the shell reads as
// a path under the root that the text did not show. Every row is judged through
// CheckIn; the "control" rows are the plain spellings that must stay allowed.

func refused(t *testing.T, cmd string, want bool) {
	t.Helper()
	if got := CheckIn(cmd, home, "").Found(); got != want {
		t.Errorf("%q: refused=%v, want %v", cmd, got, want)
	}
}

// One defect, five symptoms: only a glob word was brace-expanded. The operand
// of find/fd, cd, pushd and env -C was read as written.
func TestABraceExpandedDirectoryOperandIsReadAsEveryAlternative(t *testing.T) {
	for _, c := range []struct {
		cmd     string
		refused bool
	}{
		{"find " + root[:len(root)-1] + "{t,t} -maxdepth 1 -name 'go-zpkg*'", true},
		{"find " + home + "/Documents/VCS/GIT/{localhost,nope} -maxdepth 1 -name 'go-zpkg*'", true},
		{"find ~/Documents/VCS/GIT/{localhost,nope} -name 'go-zpkg*'", true},
		{"fd go-zpkg " + home + "/Documents/VCS/GIT/{localhost,nope}", true},
		{"cd " + root[:len(root)-1] + "{t..t} && ls -d go-*", true},
		{"pushd " + root[:len(root)-1] + "{t,t} && ls -d go-*", true},
		{"env -C " + root[:len(root)-1] + "{t,t} ls -d go-*", true},
		// controls: no alternative is the root
		{"find " + home + "/Documents/VCS/GIT/{nope,other} -name 'go-zpkg*'", false},
		{"cd " + home + "/{a,b} && ls -d go-*", false},
		{"find " + root + "/go-x{a,b} -name 'go-zpkg*'", false},
	} {
		refused(t, c.cmd, c.refused)
	}
}

// The alternative that is related to the root wins over an earlier one that is
// only placeable, whichever side of the root it lies on.
func TestAnUnrelatedAlternativeDoesNotHideTheRelatedOne(t *testing.T) {
	git := home + "/Documents/VCS/GIT"
	refused(t, "cd {/nowhere,"+root+"} && ls -d go-*", true)          // at or below the root
	refused(t, "cd {/nowhere,"+git+"} && ls -d localhost/go-*", true) // above the root
	refused(t, "cd {/nowhere,"+root+"/go-a} && ls -d ../go-*", true)  // inside a clone
	refused(t, "cd {/nowhere,/elsewhere} && ls -d go-*", false)       // control
	refused(t, "cd {/nowhere,"+git+"} && ls -d nope/go-*", false)     // control
}

// The firmlink prefix is cut on a path boundary only.
func TestUnfirmlinkCutsOnAPathBoundary(t *testing.T) {
	for in, want := range map[string]string{
		"/System/Volumes/Data":         "/",
		"/system/volumes/DATA":         "/",
		"/System/Volumes/Data/Users/a": "/Users/a",
		"/System/Volumes/Datax":        "/System/Volumes/Datax",
		"/System/Volumes/Datax/Users":  "/System/Volumes/Datax/Users",
		"/System/Volumes":              "/System/Volumes",
		"/a":                           "/a",
		"":                             "",
	} {
		if got := unfirmlink(in); got != want {
			t.Errorf("unfirmlink(%q) = %q, want %q", in, got, want)
		}
	}
}

// A find directory whose expansion is refused is not allowed on the ground that
// it was not read: an operand the budget cannot place is refused unless it is
// provably elsewhere.
func TestAnOverBudgetFindDirectoryIsRefusedNotSkipped(t *testing.T) {
	bomb := strings.Repeat("{a,b}", 40)
	// The glob rule meets the word first through CheckIn, so the search rule is
	// driven directly.
	c := func() *checker {
		return &checker{home: home, root: root, rsegs: strings.Split(strings.TrimPrefix(root, "/"), "/"), vars: map[string]string{}, bud: &cmdBudget{}}
	}
	f := c().searched("find", []string{bomb, "-name", "go-zpkg*"})
	if f.Rule != "search" {
		t.Errorf("an over-budget find directory: %+v, want a search refusal", f)
	}
	g := c().searched("find", []string{home + "/x/" + bomb, "-name", "go-zpkg*"})
	if g.Found() {
		t.Errorf("an over-budget directory provably elsewhere was refused: %+v", g)
	}
}

// A bomb in a directory operand is charged to the same budget as one in a glob.
func TestABraceBombInADirectoryOperandIsRefused(t *testing.T) {
	bomb := strings.Repeat("{a,b}", 40)                        // 2^40 alternatives
	refused(t, "find "+home+"/x/"+bomb+" -name 'go-*'", false) // provably elsewhere
	refused(t, "find "+bomb+"/"+root[1:]+" -name 'go-*'", true)
	refused(t, "cd "+bomb+" && ls -d "+root+"/go-*", true)
}

// An expansion the budget refuses is refused wherever it stands, including in
// the operand of cd/pushd/env -C. 9 pairs of `{,x}` is 512 alternatives: over
// the 256-leaf bound, but a listing the shell runs without trouble, and its
// FIRST alternative -- the one cd takes -- is the root itself. A word the guard
// cannot expand must not leave the working directory merely "unknown", which
// would make every relative word after it unplaceable and so unread.
func TestAnOperandWhoseExpansionIsRefusedDoesNotBlindTheCommand(t *testing.T) {
	bomb := root + strings.Repeat("{,x}", 9)
	refused(t, "cd "+bomb+" && ls -d go-*", true)
	refused(t, "pushd "+bomb+" && ls -d go-*", true)
	refused(t, "env -C "+bomb+" ls -d go-*", true)
	refused(t, "cd "+bomb+" && find . -maxdepth 1 -name 'go-zpkg*'", true)
	// Controls: the bound is not a blanket refusal. A directory unrelated to the
	// root carries the same shape and is allowed.
	refused(t, "cd /var/tmp/elsewhere"+strings.Repeat("{,x}", 9)+" && ls -d go-*", false)
	refused(t, "cd /var/tmp/elsewhere && ls -d go-*", false)
}

// zsh accepts any single character as a sequence endpoint: a{/../}b is a/b.
func TestASlashDotDotSlashSequenceRebuildsAParentDirectory(t *testing.T) {
	refused(t, "ls -d "+root+"{/../}go-*", true)
	refused(t, "ls -d "+root+"/go-a{/../}go-b", false) // control: root/go-b, a plain name
	if els, ok := sequence("/../"); !ok || len(els) != 1 || els[0] != "/" {
		t.Errorf("sequence(/../) = %q, %v", els, ok)
	}
}

// Extended globs: a pattern once an option is set, in the first segment.
func TestAnExtendedGlobInTheFirstSegmentIsAGlob(t *testing.T) {
	for _, c := range []struct {
		cmd     string
		refused bool
	}{
		{"setopt extendedglob; ls -d " + root + "/^x", true},
		{"shopt -s extglob; ls -d " + root + "/!(x)", true},
		{"ls -d " + root + "/@(go-a|go-b)", true},
		{"ls -d " + root + "/go-*~go-x", true},
		// controls
		{"ls -d " + root + "/go-gitsafe-gitsafe", false},
	} {
		refused(t, c.cmd, c.refused)
	}
}

// /System/Volumes/Data/Users is /Users: the same root, another spelling.
func TestTheDataVolumeFirmlinkSpellingReachesTheRoot(t *testing.T) {
	refused(t, "ls -d /System/Volumes/Data"+root+"/go-*", true)
	refused(t, "ls -d /system/volumes/data"+root+"/go-*", true)
	refused(t, "find /System/Volumes/Data"+home+"/Documents/VCS/GIT -name 'go-zpkg*'", true)
	refused(t, "ls -d /System/Volumes/Data"+root+"/go-gitsafe-gitsafe", false)
	refused(t, "ls -d /System/Volumes/Datax"+root+"/go-*", false)
	refused(t, "find /System/Volumes/Data"+home+"/Documents/VCS/GIT/localhost/.. -name 'go-zpkg*'", true)
}
