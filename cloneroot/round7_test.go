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

// A bomb in a directory operand is charged to the same budget as one in a glob.
func TestABraceBombInADirectoryOperandIsRefused(t *testing.T) {
	bomb := strings.Repeat("{a,b}", 40)                        // 2^40 alternatives
	refused(t, "find "+home+"/x/"+bomb+" -name 'go-*'", false) // provably elsewhere
	refused(t, "find "+bomb+"/"+root[1:]+" -name 'go-*'", true)
	refused(t, "cd "+bomb+" && ls -d "+root+"/go-*", true)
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
