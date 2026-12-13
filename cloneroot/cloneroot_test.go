package cloneroot

import (
	"strings"
	"testing"
)

const (
	home = "/Users/someone"
	root = "/Users/someone/Documents/VCS/GIT/localhost"
)

// check runs Check and turns a panic into a failed assertion, so a removed
// bounds guard is reported by an assertion, not by a dead test binary.
func check(t *testing.T, cmd, h string) (f Finding) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("Check(%q) panicked: %v", cmd, r)
		}
	}()
	return Check(cmd, h)
}

// The two incidents of 2026-12-13, spelled every way the root can be written,
// and the neighbours of each shape.
func TestRefusals(t *testing.T) {
	for _, c := range []struct{ name, cmd string }{
		{"the 01:04 incident", "ls -d ~/Documents/VCS/GIT/localhost/go-zpkg-*"},
		{"the 03:01 incident", "find ~/Documents/VCS/GIT/localhost -maxdepth 1 -type d -name 'go-zpkg-recipes*'"},
		{"absolute root", "ls -d " + root + "/go-zpkg-*"},
		{"$HOME root", "ls -d $HOME/Documents/VCS/GIT/localhost/go-*"},
		{"${HOME} root", "ls -d ${HOME}/Documents/VCS/GIT/localhost/go-*"},
		{"quoted glob", `ls -d "` + root + `/go-*"`},
		{"stat with trailing slash", "stat " + root + "/go-*/"},
		{"cat through a glob first segment", "cat " + root + "/*/.git/HEAD"},
		{"? metacharacter", "ls " + root + "/go-zpkg-recip?s"},
		{"[ metacharacter", "ls " + root + "/go-zpkg-[rs]*"},
		{"the bare star under the root", "ls " + root + "/*"},
		{"after &&", "cd /x && ls -d " + root + "/go-*"},
		{"behind a wrapper", "brief -n 5 -- ls -d " + root + "/go-*"},
		{"find with -iname", "find " + root + " -iname 'GO-*'"},
		{"find with -path", "find " + root + " -path '*zpkg*'"},
		{"find with -regex", "find " + root + " -regex '.*zpkg.*'"},
		{"find at an ancestor", "find ~/Documents/VCS -name 'go-zpkg*'"},
		{"find at the home directory", "find ~ -name 'go-zpkg*'"},
		{"find at home, deep enough to list the root", "find ~ -maxdepth 5 -name 'go-zpkg*'"},
		{"fd at home, deep enough to list the root", "fd --max-depth 5 zpkg ~"},
		{"find from slash", "find / -name 'go-zpkg*'"},
		{"cd to the root then a bare glob", "cd " + root + " && ls go-*"},
		{"cd to the root with ~", "cd ~/Documents/VCS/GIT/localhost && ls -d go-zpkg-*"},
		{"cd to the root then a glob after a semicolon", "cd " + root + "; ls go-*"},
		{"pushd to the root then a bare glob", "pushd " + root + " && ls go-*"},
		{"pushd to the root, then a star", "pushd " + root + " >/dev/null && ls *"},
		{"cd with -- to the root", "cd -- " + root + " && ls go-*"},
		{"cd to an ancestor then a path through the root", "cd ~/Documents/VCS/GIT && ls localhost/go-*"},
		{"cd to home then a path through the root", "cd && ls Documents/VCS/GIT/localhost/go-*"},
		{"a subshell", "(cd " + root + " && ls go-*)"},
		{"a subshell with a space after the parenthesis", "( cd " + root + " && ls go-*)"},
		{"a group with a space after the brace", "{ cd " + root + "; ls go-*; }"},
		{"an assignment-only segment keeps the directory", "cd " + root + " && X=1 && ls go-*"},
		{"a relative cd up to an ancestor", "cd " + root + " && cd .. && ls localhost/go-*"},
		{"a relative cd up twice", "cd " + root + " && cd ../.. && ls GIT/localhost/go-*"},
		{"find at slash, deep enough to list the root", "find / -maxdepth 7 -name 'go-*'"},
		{"find with a depth that is not a number", "find ~ -maxdepth $N -name 'go-*'"},
		{"pushd +N/.. resolves to the root", "cd " + root + " && pushd +1/.. && ls go-*"},
		{"cd $X/.. is the root", "cd " + root + " && cd $X/.. && ls go-*"},
		{"cd ${X}/.. is the root", "cd " + root + " && cd ${X}/.. && ls go-*"},
		{"cd ~user/.. is the root", "cd " + root + " && cd ~u/.. && ls go-*"},
		{"cd $HOMEDIR/.. is the root", "cd " + root + " && cd $HOMEDIR/.. && ls go-*"},
		{"cd behind an assignment", "X=1 cd " + root + " && ls go-*"},
		{"cd then find with no directory", "cd " + root + " && find . -name 'go-*'"},
		{"cd then find with no operand at all", "cd " + root + " && find -name 'go-*'"},
		{"cd to the root then a relative find", "cd ~/Documents/VCS/GIT && find localhost -iname 'go-*'"},
		{"find with -L before the directory", "find -L " + root + " -name 'go-*'"},
		{"find behind an assignment", "LC_ALL=C find " + root + " -name 'go-*'"},
		{"find behind sudo", "sudo find " + root + " -name 'go-*'"},
		{"fd with a prefix", "fd go-zpkg- " + root},
		{"fd with a glob", "fd -g 'go-zpkg-*' ~/Documents/VCS/GIT/localhost"},
		{"fd with --search-path", "fd --search-path " + root + " zpkg"},
		{"fd with typed options before the pattern", "fd -t d -d 1 zpkg " + root},
		{"fd with an exec tail after the operands", "fd zpkg " + root + " -x ls"},
		{"fd with the operands after --", "fd -- zpkg " + root},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := check(t, c.cmd, home)
			if !f.Found() {
				t.Fatalf("not refused: %s", c.cmd)
			}
			if f.Why == "" || f.Match == "" {
				t.Errorf("empty explanation: %+v", f)
			}
		})
	}
}

// ⛔ THE FALSE POSITIVES: each row is a command that must keep working, because
// a rule that refuses them is worse than none.
func TestAllowed(t *testing.T) {
	for _, c := range []struct{ name, cmd string }{
		{"a glob inside one clone", "ls " + root + "/go-zpkg-recipes-readme/projects/*"},
		{"a glob inside one clone, with ~", "ls ~/Documents/VCS/GIT/localhost/go-zpkg-recipes-readme/*.md"},
		{"git grep inside one clone", "git -C " + root + "/go-gitsafe-gitsafe grep -n -- '*.go'"},
		{"go test", "go test ./..."},
		{"go build", "go build ./..."},
		{"an exact path", "cat " + root + "/go-gitsafe-gitsafe/.git/HEAD"},
		{"an exact path with ~", "git -C ~/Documents/VCS/GIT/localhost/go-gitsafe-gitsafe rev-parse HEAD"},
		{"the root itself, no glob", "ls -d " + root},
		{"the root with a trailing slash", "ls " + root + "/"},
		{"find in a single clone", "find " + root + "/go-gitsafe-gitsafe -name '*.hcl'"},
		{"find in a single clone with a regex", "find ~/Documents/VCS/GIT/localhost/go-x -regex '.*\\.go'"},
		{"find in the root with a literal name", "find " + root + " -maxdepth 1 -name go-gitsafe-gitsafe"},
		{"find in the root with no pattern", "find " + root + " -maxdepth 1 -type d"},
		{"find elsewhere", "find /var/log -name '*.log'"},
		{"find in a sibling of the root", "find ~/Documents/VCS/GIT/other -name '*.go'"},
		{"a glob under a directory that is not the root", "ls ~/Documents/VCS/GIT/other/go-*"},
		{"a glob under home", "ls ~/Documents/*"},
		{"a glob in the working directory", "ls go-*"},
		{"find at home, stopping above the root", "find ~ -maxdepth 3 -name 'Doc*'"},
		{"find at home, stopping at the root", "find ~ -maxdepth 4 -name 'local*'"},
		{"find at slash, stopping above the root", "find / -maxdepth 2 -name 'Us*'"},
		{"find in the root, depth 0", "find " + root + " -maxdepth 0 -name 'local*'"},
		{"fd at home, stopping above the root", "fd -d 2 Doc ~"},
		{"cd into one clone then a glob", "cd " + root + "/go-gitsafe-gitsafe && ls *.go"},
		{"cd into one clone with ~ then a find", "cd ~/Documents/VCS/GIT/localhost/go-x && find . -name '*.hcl'"},
		{"pushd into one clone then a glob", "pushd " + root + "/go-x && ls *"},
		{"cd elsewhere then a glob", "cd /var/log && ls go-*"},
		{"cd to the root then an exact name", "cd " + root + " && ls go-gitsafe-gitsafe"},
		{"cd to the root then a glob inside a clone", "cd " + root + " && ls go-x/*"},
		{"cd to the root then a quoted pattern", "cd " + root + " && git -C go-x grep -n 'f*' -- '*.go'"},
		{"cd to the root then an option", "cd " + root + " && ls -d --color=never go-x"},
		{"cd to the root then a find in one clone", "cd " + root + " && find go-x -name '*.go'"},
		{"cd to the root then a find with a depth stopping at it", "cd " + root + " && find . -maxdepth 0 -name 'x*'"},
		{"cd to the root and back out into a clone", "cd " + root + " && cd go-x && ls *"},
		{"cd - forgets the directory", "cd " + root + " && cd - && ls go-*"},
		{"popd forgets the directory", "pushd " + root + " && popd && ls go-*"},
		{"cd to a variable forgets the directory", "cd " + root + " && cd $X && ls go-*"},
		{"a relative cd from an unknown directory", "cd localhost && ls go-*"},
		{"the directory of an earlier line is not known", "ls go-*\ncd " + root},
		{"cd with no glob after it", "cd " + root},
		{"cd to an unrelated directory under home", "cd ~/Documents/VCS/GIT/other && ls go-*"},
		{"cd - forgets a directory that would otherwise be home", "cd " + root + " && cd - && ls Documents/VCS/GIT/localhost/go-*"},
		{"cd to a variable forgets a directory that would otherwise be home", "cd " + root + " && cd $X && ls Documents/VCS/GIT/localhost/go-*"},
		{"find at slash, stopping at the root", "find / -maxdepth 6 -name 'Us*'"},
		{"fd with no argument", "fd"},
		{"fd with options only", "fd -H -t d"},
		{"a bare assignment", "X=1"},
		{"a lone parenthesis", "( )"},
		{"cd to the root only inside a quoted heredoc", "cat <<'EOF'\ncd " + root + "\nEOF\nls go-*"},
		{"fd in a single clone", "fd '\\.go$' " + root + "/go-gitsafe-gitsafe"},
		{"fd elsewhere", "fd zpkg /var/log"},
		{"fd with a pattern and no directory", "fd zpkg"},
		{"a word that happens to be find", "grep find " + root + "/go-x/README.md"},
		{"echo of the word", "echo find " + root + " -name 'a*'"},
		{"a glob in the second segment only", "ls -d " + root + "/go-gitsafe-gitsafe/*"},
		{"a mention in a quoted heredoc", "cat <<'EOF'\nls -d " + root + "/go-*\nEOF"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if f := check(t, c.cmd, home); f.Found() {
				t.Fatalf("refused %q: %+v", c.cmd, f)
			}
		})
	}
}

// With no home the root cannot be placed, and every doubt allows.
func TestNoHomeAllows(t *testing.T) {
	for _, h := range []string{"", "/"} {
		if f := check(t, "ls -d ~/Documents/VCS/GIT/localhost/go-*", h); f.Found() {
			t.Errorf("home %q: refused %+v", h, f)
		}
	}
}

// A refusal of a search from above the root says WHY and what to run instead.
func TestSearchRefusalNamesTheNextCommand(t *testing.T) {
	f := check(t, "find ~ -name 'x*'", home)
	if !f.Found() {
		t.Fatal("not refused")
	}
	for _, want := range []string{"descends into every clone", "ONE clone", "-maxdepth", "--max-depth"} {
		if !strings.Contains(f.Why, want) {
			t.Errorf("Why does not mention %q: %s", want, f.Why)
		}
	}
}

func TestAdviceNamesTheTwoWaysOut(t *testing.T) {
	for _, want := range []string{"rev-parse HEAD", ".git/HEAD", "re-clone", "NAMED"} {
		if !strings.Contains(Advice, want) {
			t.Errorf("Advice does not mention %q", want)
		}
	}
}
