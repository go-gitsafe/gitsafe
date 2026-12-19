package msgfile

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func TestRound24RefusedShapes(t *testing.T) {
	fed := "git commit -F " + r22Shared
	for _, cmd := range []string{
		// the command itself is among the words xargs reads.
		"xargs env <<< '" + fed + "'", "xargs timeout 5 <<< '" + fed + "'", "xargs nice <<< '" + fed + "'",
		"xargs env <<EOF\n" + fed + "\nEOF",
		"xargs env <<< 'GIT_CONFIG_KEY_0=alias.c git c'",
		"xargs mywrapper <<< 'GIT_CONFIG_KEY_0=alias.c git c'",
		"xargs env -S 'git commit' <<< '-F " + r22Shared + "'",
		"{ xargs env -S 'git commit'; } <<< '-F " + r22Shared + "'",
		// the words come from the compound command around xargs.
		"{ xargs git commit; } <<< '-F " + r22Shared + "'",
		"(xargs git commit) <<< '-F " + r22Shared + "'",
		"{ xargs git commit; } <<EOF\n-F " + r22Shared + "\nEOF",
		"while true; do xargs git commit; done <<< '-F " + r22Shared + "'",
		"if true; then xargs git commit; fi <<< '-F " + r22Shared + "'",
		"{ { xargs git commit; } <<< x; } <<< '-F " + r22Shared + "'",
		"{ { true; } <<< x; xargs git commit; } <<< '-F " + r22Shared + "'",
		"f() { xargs git commit; } <<< '-F " + r22Shared + "'",
		// the default macOS volume ignores case.
		"git commit -F /private/tmp/CLAUDE-501/s/1/scratchpad/c218.txt",
		"git commit -F /private/tmp/claude-501/s/1/SCRATCHPAD/c218.txt",
		// a message that starts with a dash may be an option.
		"timeout 60 git commit -m '--file is refused'",
		"timeout 60 git commit '-Fmy notes -F'", "timeout 60 git commit '--message=-F x'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q: want it refused, it is admitted", cmd)
		}
	}
}

func TestRound24EverydayCommandsAreAdmitted(t *testing.T) {
	for _, cmd := range []string{
		`priorart --repo go-gitsafe/gitsafe "git commit -F in the scratchpad"`,
		`agentsync claim --note "guard: git commit -F" go-gitsafe/gitsafe`,
		`timeout 60 git commit --message="refuse --file abbreviations"`,
		`timeout 60 git commit -m"refuse --file abbreviations"`, `timeout 60 git commit -am"Fix the -F reader"`,
		"timeout 60 git commit '-m--file is refused'", // in one word it can only be the text of -m
		"GIT_CONFIG_GLOBAL=/srv/alias.conf git log", "env GIT_CONFIG_SYSTEM=/srv/alias.conf git log",
		"GIT_CONFIG=/srv/alias.conf git config -l",
		"xargs env <<< 'git commit -m x'", "xargs env <<< A=b", "env FOO='" + "git commit -F m'",
		"{ xargs git commit -m x; } <<< notes",
		"{ true; } <<< '-F m'; xargs git commit -m x", // the words went to the first command only
		"{ git commit -m x; } <<< '-F m'",             // git commit reads no words there
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q: want it admitted, got %q", cmd, f.Why)
		}
	}
}

// The README states these limits; a change here must change it too.
func TestRound24StatedLimits(t *testing.T) {
	for _, cmd := range []string{
		"/usr/bin/gi* commi* -F " + r22Shared,
		"C='git commit'; $C -F " + r22Shared,
		"xargs git commit < <(echo -F " + r22Shared + ")",
		"f() { xargs git commit; }; f <<< '-F " + r22Shared + "'",
		"watch 'x:git commit -F " + r22Shared + "'",
		"timeout 60 ghp{r,} edit 1 --body-file " + r22Shared,
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q is refused now (%s): correct the README, which says it is not followed", cmd, f.Why)
		}
	}
	for _, cmd := range []string{
		"timeout 60 git tag $V", "(git tag $V)", "env git merge $B", "(git commit -m fix $F)",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted now: correct the README, which says it is refused", cmd)
		}
	}
}

// tailReader is what readersAfter must answer for one tail, read word by word
// from the first: the plain reading, quadratic when it is asked of every tail.
func tailReader(args []string) bool {
	for _, x := range args {
		if readerSubs[x] || definesAlias(x) {
			return true
		}
	}
	value, unsure := false, false
	for _, x := range args {
		switch {
		case strings.Contains(x, unknown):
			return true
		case value:
			value = false
		case x == "-C" || x == "-c":
			value = true
		case strings.HasPrefix(x, "-"):
			skip, known := gitGlobalOption(x)
			value, unsure = skip, unsure || !known
		case strings.ContainsAny(x, "{*?["):
			return true
		case !unsure:
			return false
		}
	}
	return false
}

func TestRound24ReadersAfterIsTheReadingOfEveryTail(t *testing.T) {
	vocabulary := []string{"-C", "-c", "--git-dir", "--git-dir=x", "-p", "--odd", "-o", "log", "x*", "{a", unknown, "a" + unknown, "-" + unknown, "-x*", "commit", "alias.c=x"}
	r := rand.New(rand.NewPCG(1, 2))
	yes := 0
	for range 20000 {
		args := make([]string, r.IntN(7))
		for i := range args {
			// the last two settle the answer alone, so they are rare.
			n := len(vocabulary) - 2
			if r.IntN(20) == 0 {
				n += 2
			}
			args[i] = vocabulary[r.IntN(n)]
		}
		got := readersAfter(args)
		for i := range got {
			if want := tailReader(args[i:]); got[i] != want {
				t.Fatalf("readersAfter(%q)[%d] = %v, the tail read alone says %v", args, i, got[i], want)
			} else if want {
				yes++
			}
		}
	}
	if yes == 0 {
		t.Error("no tail names a reader: the comparison proves nothing")
	}
}

// A $PWD of 900 words, 80 times over, took 51 s in one Check, 25 times MaxTime,
// and a hook that times out lets the command through.
func TestRound24ManyWordsAreReadInTime(t *testing.T) {
	for name, cmd := range map[string]string{
		"blanks": `cd "/a ` + strings.Repeat("git ", 900) + `"; foo -F` + strings.Repeat(` "$PWD"`, 80),
		"list":   `cd "/a,{` + strings.Repeat("git,", 900) + `"; foo -F` + strings.Repeat(` "$PWD"`, 80),
		"budget": `cd "/a ` + strings.Repeat("x ", 1800) + `"; foo -F` + strings.Repeat(` "$PWD"`, 500),
		"dashes": `cd "/a ` + strings.Repeat("-", 3600) + `"; foo git` + strings.Repeat(` "$PWD"`, 80),
	} {
		start := time.Now()
		f := Check(cmd, "/srv", "/home/u")
		if took := time.Since(start); took > 2*MaxTime {
			t.Errorf("%s: %d bytes took %v, over twice the bound of %v", name, len(cmd), took, MaxTime)
		}
		if spent := strings.Contains(f.Why, "build more than"); spent != (name == "budget") {
			t.Errorf("%s: refused for the budget = %v (%q)", name, spent, f.Why)
		}
	}
}

func TestRound24WordsAreChargedBeforeTheyAreSplit(t *testing.T) {
	for _, c := range []struct {
		args         []string
		words, bytes int
	}{
		{nil, 0, 0}, {[]string{"a"}, 1, 1}, {[]string{"a b", "c"}, 3, 4}, {[]string{"{a,b}"}, 8, 10},
		{[]string{"a b", "{a,b}"}, 12, 16}, {[]string{"{a b}"}, 4, 5}, {[]string{"a\u00a0b"}, 2, 4},
	} {
		w := &walker{b: &budget{}}
		if !w.chargeWords(c.args) || w.b.mem != c.words*WordCost+c.bytes*WordByteCost {
			t.Errorf("chargeWords(%q) charged %d bytes, want %d words of %d bytes in all", c.args, w.b.mem, c.words, c.bytes)
		}
	}
	w := &walker{b: &budget{mem: MaxMemory}}
	if w.chargeWords([]string{"a"}) || !w.found.Found() {
		t.Error("a word over the budget is not refused")
	}
}
