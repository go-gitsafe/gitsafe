package cloneroot

import (
	"runtime"
	"strings"
	"testing"
)

// The reproductions of the security review of #226, each with the verdict it
// must now have. cwd "" is an unknown working directory.
func TestReview226Verdicts(t *testing.T) {
	long := strings.Repeat("j", 4100)
	many := strings.Repeat("x,", 256)
	for _, c := range []struct {
		name, cmd, cwd string
		refused        bool
	}{
		// finding 2: ordinary shell from the clone root is not a listing
		{"test bracket", "[ -d go-x-y ] && echo yes", root, false},
		{"double bracket", "[[ -d go-x-y ]] && echo yes", root, false},
		{"arithmetic", "echo $((2*3))", root, false},
		{"case arm", "case $x in *) echo y;; esac", root, false},
		{"case arm after a pattern, a glob in the body", "case $x in a) ls go-*;; esac", root, true},
		{"unquoted heredoc prose", "cat > go-x-y/msg.txt <<EOF\n* first item\nEOF", root, false},
		{"unquoted heredoc that runs a command", "cat <<EOF\n$(ls -d " + root + "/go-zpkg-*)\nEOF", "", true},
		{"quoted regex to git grep", "git grep -n '" + root + "/[a-z]'", "", false},
		{"quoted glob is still a listing", `ls -d "` + root + `/go-*"`, "", true},
		{"a real glob next to a test", "[ -d go-x-y ] && ls go-*", root, true},
		// finding 3
		{"find exact name then regex", "find " + root + " -maxdepth 1 -name x -o -regex '.*/go-zpkg.*'", "", true},
		{"find regex alone", "find " + root + " -maxdepth 1 -regex '.*/go-zpkg.*'", "", true},
		{"find exact name alone under a depth limit", "find " + root + " -maxdepth 1 -name x", "", false},
		// finding 4: an overflow is refused, never allowed
		{"brace word over 4096", "ls -d ~/Documents/VCS/GIT/{localhost," + long + "}/go-zpkg-*", "", true},
		{"brace alternatives over 256", "ls -d ~/Documents/VCS/GIT/{" + many + "localhost}/go-zpkg-*", "", true},
		{"work bound alone: 256 alternatives, then 700 open braces", "ls {" + strings.Repeat(",", 255) + "}" + strings.Repeat("{", 700), "", true},
		{"nested braces over the work bound", "echo " + strings.Repeat("{,}", 40), "", true},
		{"small braces", "ls -d ~/Documents/VCS/GIT/{x,localhost}/go-zpkg-*", "", true},
		// finding 5, each shell side measured (bash and zsh print the quote)
		{"ansi-c quote holds an escaped quote", "echo $'\\'' ; ls -d " + root + "/go-zpkg-* #'", "", true},
		{"redirection before find", "</dev/null find " + root + " -maxdepth 1 -name 'go-zpkg*'", "", true},
		{"redirection glued to cd", "cd " + root + ">/dev/null && ls -d go-zpkg-*", "", true},
		{"descriptor redirection", "ls 2>/dev/null -d " + root + "/go-zpkg-*", "", true},
		{"heredoc glued to bash", "bash<<'EOF'\nls -d " + root + "/go-zpkg-*\nEOF", "", true},
		{"subshell cd does not outlive it", "cd /var/log; (cd " + root + "); ls -d go-*", "", false},
		{"subshell cd inside is seen", "cd /var/log; (cd " + root + "; ls -d go-zpkg-*)", "", true},
		{"cd before a subshell stays", "cd " + root + "; (cd /var/log); ls -d go-zpkg-*", "", true},
		{"a bare + inside -exec does not end it", "find " + root + " -name 'go-z*' -exec echo + -maxdepth 0 {} ;", "", true},
		{"{} + ends -exec", "find " + root + " -maxdepth 0 -name 'go-z*' -exec echo {} +", "", false},
		{"caffeinate -t takes a value", "caffeinate -t 5 find " + root + " -name 'go-z*'", "", true},
		// docs A, B, C: the README and package doc state exactly these
		{"quoted * in an absolute word counts", `grep -n "` + root + `/go-*" notes.txt`, "", true},
		{"quoted ? in an absolute word counts", `ls -d "` + root + `/go-zpkg-?"`, "", true},
		{"quoted [ in an absolute word never counts", `ls -d "` + root + `/go-[a-z]"`, "", false},
		{"escaped * never counts", `ls -d ` + root + `/go-\*`, "", false},
		{"brace alternatives without a glob", "ls -d " + root + "/{go-zpkg-a,go-zpkg-b}", "", false},
		{"brace alternative holding a glob", "ls -d " + root + "/{go-*,}", "", true},
		{"fd with no pattern", "fd . " + root, "", true},
		{"fd with a pattern", "fd zpkg " + root, "", true},
	} {
		f := CheckIn(c.cmd, home, c.cwd)
		if f.Found() != c.refused {
			t.Errorf("%s: refused=%v (%+v), want %v\n  %q", c.name, f.Found(), f, c.refused, trunc(c.cmd))
		}
	}
}

func trunc(s string) string {
	if len(s) > 100 {
		return s[:100] + "…"
	}
	return s
}

// A brace word bounds its WORK, not only its result: words of about 700 bytes
// are refused at a few KiB. Deleting the work bound turns this red (the
// 4096-byte shape, which took 1941 MiB per word, is held by the child-process
// test in cmd/guard-bash; these are shrunk so a mutant fails fast, not hangs).
func TestBraceBombIsRefusedAndCheap(t *testing.T) {
	heavy := "{" + strings.Repeat(",", 255) + "}" + strings.Repeat("{", 700-257)
	words := map[string]string{
		"heavy":          heavy,
		"pairs":          strings.Repeat("{,}", 700/3),
		"open run pairs": strings.Repeat("{", 400) + strings.Repeat("{,}", 100),
		"a,b pairs":      strings.Repeat("{a,b}", 700/5),
	}
	for name, w := range words {
		cmd := ": " + strings.Repeat(w+" ", 8)
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		f := CheckIn(cmd, home, "")
		runtime.ReadMemStats(&b)
		if !f.Found() || f.Rule != "glob" {
			t.Errorf("%s: not refused: %+v", name, f)
		}
		if got := (b.TotalAlloc - a.TotalAlloc) >> 20; got > 64 {
			t.Errorf("%s: %d MiB allocated for a %d-byte command", name, got, len(cmd))
		}
	}
}

// Bounds are per word: a long command of small words is read in full.
func TestManySmallBraceWordsAreRead(t *testing.T) {
	cmd := strings.Repeat("echo {a,b}x ", 2000) + "; ls -d " + root + "/go-zpkg-*"
	if f := CheckIn(cmd, home, ""); !f.Found() {
		t.Error("a glob after 2000 small brace words was not seen")
	}
}
