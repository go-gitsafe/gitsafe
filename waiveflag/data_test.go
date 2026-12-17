package waiveflag

import (
	"testing"

	"github.com/go-gitsafe/gitsafe/waiveenv"
)

func wordsOf(cmd string) [][]waiveenv.Word { return waiveenv.Words(cmd) }

// Quoted data handed to a program that only displays or records it is not argv
// of a gated program: these stay allowed.
func TestDataGivenToANonExecutingProgramIsAllowed(t *testing.T) {
	for _, c := range []string{
		`grep -rn -- --no-review .`,
		`grep -rn -- --waive docs`,
		`rg --no-review src`,
		`git grep -- --no-review`,
		`git -C /x grep -n -- --waive`,
		`git --no-pager log --grep=--waive`,
		`git log --grep '--no-release'`,
		`git commit -m 'stop setting MODTIDY_WAIVE=1 on pushes'`,
		`git commit -m 'the --no-review flag is for people'`,
		`git tag -m 'BUILDSCAN_SKIP is retired' v1`,
		`recur --memory m --accept lesson --gate 'refuses MUTSWEEP_SKIP=1 on the line'`,
		`ghissue --new o/r --title t --body 'the --waive hatch'`,
		`echo --no-review`,
		`echo BUILDSCAN_SKIP`,
	} {
		if f := Check(c); f.Found() {
			t.Errorf("refused: %q: %+v", c, f)
		}
	}
}

// Every execution path stays refused when a gated program is named: a quoted
// heredoc fed to xargs, a file written then run, an interpreter that builds the
// flag, an encoded printf piped to xargs.
func TestAnExecutionPathOnAGatedLineIsRefused(t *testing.T) {
	for _, c := range []string{
		"xargs ghmerge <<'EOF'\n--no-review r o/r 1\nEOF",
		"xargs ghrelease <<'EOF'\n--waive x o/r v1.0.0\nEOF",
		"xargs -n1 ghmerge <<'EOF'\n--no-review\nEOF",
		"xargs A=1 ghmerge o/r 1 <<'EOF'\nreason\nEOF",
		"ghm''erge o/r 1 <<'EOF'\nreason\nEOF\npython3 x.py",
		"parallel ghmerge <<'EOF'\n--no-review\nEOF",
		"cat > f <<'EOF' && bash f\nghmerge --no-review r o/r 1\nEOF",
		"cat > f <<'EOF'\nghmerge --waive r o/r 1\nEOF\nbash f",
		"cat <<'EOF'\nBUILDSCAN_SKIP=1 ghmerge o/r 1\nEOF",
		"cat > f <<'EOF' && bash f\nghmerge --no-rev''iew r o/r 1\nEOF",
		"cat > f <<'EOF' && bash f\nghmerge --no-review 'x\nEOF",
		"cat > f <<'EOF' && bash f\nghmerge r o/r 1 # --no-review\nEOF",
		"cat > f <<'EOF' && bash f\nghmerge o/r 1 # BUILDSCAN_SKIP=1\nEOF",
		"echo 'ghmerge --no-review r o/r 1' > f; bash f",
		"echo ghmerge --no-review r o/r 1 | tee f; bash f",
		"git commit -m 'ghmerge --waive'",
		`python3 -c 'import os; os.system("ghmerge " + "-"*2 + "no-review r o/r 1")'`,
		`perl -e 'system("ghmerge", "--" . "no-review", "r", "o/r", "1")'`,
		`awk 'BEGIN { system("ghmerge " "--" "no-review r o/r 1") }'`,
		`ruby -e 'system("ghmerge", "-" * 2 + "waive")'`,
		`node -e 'require("child_process").execSync("ghmerge --" + "waive x o/r 1")'`,
		`printf '\x2d\x2dno-review\n' | xargs ghmerge r o/r 1`,
		`printf '\x2d\x2dwaive\n' | xargs -I{} ghrelease {} x o/r v1.0.0`,
		`printf '\x2d\x2dno-review r\n' | xargs sh -c 'ghmerge "$@" o/r 1' _`,
		`printf '\x2d\x2dno-review\n' | sudo xargs ghmerge r o/r 1`,
	} {
		if f := Check(c); !f.Found() {
			t.Errorf("allowed: %q", c)
		}
	}
	// What the reviewer's payloads must NOT lose: a gated command that reads its
	// review and nothing else, with a feeder or interpreter far from it.
	for _, c := range []string{
		`ghmerge --review https://github.com/o/r/pull/1#issuecomment-1 o/r 1`,
		`git ls-files | xargs grep ghmerge`,
		`python3 gen.py`,
		"cat <<'EOF'\nhello\nEOF",
		"cat > f <<'EOF'\nthe ghmerge program\nEOF",
	} {
		if f := Check(c); f.Found() {
			t.Errorf("refused: %q: %+v", c, f)
		}
	}
}

// The data exemption never covers a program that can run its words.
func TestDataCommandBoundaries(t *testing.T) {
	// A command word that expands is not the program its text spells.
	if dataCommand([]waiveenv.Word{{Text: "echo", Expands: true}, {Text: "x"}}, 0) {
		t.Error("an expanding command word is exempt")
	}
	if !dataCommand([]waiveenv.Word{{Text: "echo"}, {Text: "x"}}, 0) {
		t.Error("a plain echo is not exempt")
	}
	if dataCommand(nil, 0) {
		t.Error("no command is exempt")
	}
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{`echo x`, true},
		{`grep x f`, true},
		{`rg x`, true},
		{`rg --pre-glob x y`, false},
		{`git log`, true},
		{`git -C d log`, true},
		{`git -c a=b log`, false},
		{`git`, false},
		{`git frobnicate`, false},
		{`git grep --open-files-in-pager=sh x`, false},
		{`git diff --ext-diff`, false},
		{`echo x > f`, false},
		{`echo x 2>&1`, true},
		{`echo x &> f`, false},
		{`$x y`, false},
		{`bash -c x`, false},
		{`FOO=1`, false},
	} {
		cmds := wordsOf(c.cmd)
		idx := commandIndex(cmds[0])
		if got := dataCommand(cmds[0], idx); got != c.want {
			t.Errorf("dataCommand(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}
