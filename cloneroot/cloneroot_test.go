package cloneroot

import (
	"strings"
	"testing"
)

const (
	home = "/Users/someone"
	root = "/Users/someone/Documents/VCS/GIT/localhost"
)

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
		{"find at the home directory", "find ~ -maxdepth 4 -name 'go-zpkg*'"},
		{"find with -L before the directory", "find -L " + root + " -name 'go-*'"},
		{"find behind an assignment", "LC_ALL=C find " + root + " -name 'go-*'"},
		{"find behind sudo", "sudo find " + root + " -name 'go-*'"},
		{"fd with a prefix", "fd go-zpkg- " + root},
		{"fd with a glob", "fd -g 'go-zpkg-*' ~/Documents/VCS/GIT/localhost"},
		{"fd with --search-path", "fd --search-path " + root + " zpkg"},
		{"fd with typed options before the pattern", "fd -t d -d 1 zpkg " + root},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := Check(c.cmd, home)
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
		{"fd in a single clone", "fd '\\.go$' " + root + "/go-gitsafe-gitsafe"},
		{"fd elsewhere", "fd zpkg /var/log"},
		{"fd with a pattern and no directory", "fd zpkg"},
		{"a word that happens to be find", "grep find " + root + "/go-x/README.md"},
		{"echo of the word", "echo find " + root + " -name 'a*'"},
		{"a glob in the second segment only", "ls -d " + root + "/go-gitsafe-gitsafe/*"},
		{"a mention in a quoted heredoc", "cat <<'EOF'\nls -d " + root + "/go-*\nEOF"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if f := Check(c.cmd, home); f.Found() {
				t.Fatalf("refused %q: %+v", c.cmd, f)
			}
		})
	}
}

// With no home the root cannot be placed, and every doubt allows.
func TestNoHomeAllows(t *testing.T) {
	for _, h := range []string{"", "/"} {
		if f := Check("ls -d ~/Documents/VCS/GIT/localhost/go-*", h); f.Found() {
			t.Errorf("home %q: refused %+v", h, f)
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
