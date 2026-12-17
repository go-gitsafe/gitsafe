package waiveflag

import "testing"

func TestRefused(t *testing.T) {
	rows := []struct{ name, cmd, flag string }{
		{"the incident", `ghmerge --no-release "vpx has no Go change" --no-review "reviewed by hand" go-avkit/vpx 32`, "--no-release"},
		{"no-review alone", `ghmerge --no-review "x" o/r 1`, "--no-review"},
		{"equals form", `ghmerge --no-review=x o/r 1`, "--no-review"},
		{"waive", `ghmerge --waive x o/r 1`, "--waive"},
		{"issues-waiver", `ghrelease --issues-waiver x o/r v0.1.0`, "--issues-waiver"},
		{"issues-waiver equals", `ghrelease --issues-waiver=x o/r v0.1.0`, "--issues-waiver"},
		{"last position", `ghmerge o/r 1 --no-review x`, "--no-review"},
		{"after review", `ghmerge --review https://x/y o/r 1 --no-release x`, "--no-release"},
		{"and chain", `cd /x && ghmerge --no-review x o/r 1`, "--no-review"},
		{"or chain", `false || ghmerge --no-review x o/r 1`, "--no-review"},
		{"semicolon", `echo hi; ghmerge --no-review x o/r 1`, "--no-review"},
		{"env prefix", `FOO=1 ghmerge --no-review x o/r 1`, "--no-review"},
		{"env wrapper", `env FOO=1 ghmerge --no-review x o/r 1`, "--no-review"},
		{"sudo user", `sudo -u me ghmerge --no-review x o/r 1`, "--no-review"},
		{"timeout", `timeout 30 ghmerge --no-review x o/r 1`, "--no-review"},
		{"subshell", `(ghmerge --no-review x o/r 1)`, "--no-review"},
		{"command substitution", `echo $(ghmerge --no-review x o/r 1)`, "--no-review"},
		{"backticks", "echo `ghmerge --no-review x o/r 1`", "--no-review"},
		{"bash -c", `bash -c 'ghmerge --no-review x o/r 1'`, "--no-review"},
		{"bash -c compound", `bash -c "cd /x && ghmerge --no-release x o/r 1"`, "--no-release"},
		{"sh -lc", `sh -lc 'ghrelease --waive x o/r v1.0.0'`, "--waive"},
		{"eval", `eval "ghmerge --no-review x o/r 1"`, "--no-review"},
		{"absolute path", `/Users/u/.local/bin/ghmerge --no-review x o/r 1`, "--no-review"},
		{"tilde path", `~/.local/bin/ghmerge --no-review x o/r 1`, "--no-review"},
		{"quoted flag", `ghmerge "--no-review" x o/r 1`, "--no-review"},
		{"after cd and newline", "cd /x\nghmerge --no-review x o/r 1", "--no-review"},
		{"in a brace group", `{ ghmerge --no-review x o/r 1; }`, "--no-review"},
		{"in an if", `if true; then ghmerge --no-review x o/r 1; fi`, "--no-review"},
		{"xargs", `echo o/r | xargs ghmerge --waive x`, "--waive"},
	}
	for _, r := range rows {
		f := Check(r.cmd)
		if !f.Found() || f.Flag != r.flag {
			t.Errorf("%s: Check(%q) = %+v, want flag %s", r.name, r.cmd, f, r.flag)
		}
	}
}

func TestEvasionsByClassAreRefused(t *testing.T) {
	rows := []struct{ name, cmd string }{
		{"ansi-c word", `ghmerge $'--no-review' "x" o/r 1`},
		{"ansi-c hex", `ghmerge $'\x2d\x2dno-review' "x" o/r 1`},
		{"ansi-c octal", `ghmerge $'\055\055no-review' "x" o/r 1`},
		{"ansi-c unicode", `ghmerge $'--no-review' "x" o/r 1`},
		{"ansi-c spliced", `ghmerge --no-$'review' "x" o/r 1`},
		{"ansi-c program", `$'ghmerge' --no-review x o/r 1`},
		{"locale quotes", `ghmerge $"--no-review" x o/r 1`},
		{"substitution in double quotes", `echo "$(ghmerge --no-review x o/r 1)"`},
		{"backticks in double quotes", "echo \"`ghmerge --no-review x o/r 1`\""},
		{"nested quotes in substitution", `echo "$(echo "a" ; ghmerge --no-review x o/r 1)"`},
		{"substitution in a default expansion", `echo "${v:-$(ghmerge --no-review x o/r 1)}"`},
		{"timeout seconds suffix", `timeout 300s ghmerge --no-review x o/r 1`},
		{"timeout minutes suffix", `timeout 5m ghmerge --no-review x o/r 1`},
		{"timeout days float", `timeout 0.5d ghmerge --no-review x o/r 1`},
		{"timeout exponent", `timeout 1e2 ghmerge --no-review x o/r 1`},
		{"timeout hex exponent", `timeout 0x1p0d ghmerge --no-review x o/r 1`},
		{"continuation inside a flag", "ghmerge --no-\\\nreview x o/r 1"},
		{"continuation at column 0", "ghmerge \\\n--no-review x o/r 1"},
		{"continuation inside double quotes", "ghmerge \"--no-\\\nreview\" x o/r 1"},
		{"variable argument", `ghmerge $f x o/r 1`},
		{"braced variable argument", `ghmerge ${f} x o/r 1`},
		{"array argument", `ghmerge "${a[@]}" x o/r 1`},
		{"quoted variable argument", `ghmerge "$f" x o/r 1`},
		{"substitution argument", `ghmerge "$(cat f)" x o/r 1`},
		{"variable spliced in a word", `ghrelease --no-$x o/r v1.0.0`},
		{"pipe into a shell", `echo 'ghmerge --no-review x o/r 1' | bash`},
		{"pipe into sh -s", `echo ghmerge | sh -s`},
		{"pipe into a shell with options", `echo ghmerge | bash -e`},
		{"process substitution", `bash <(echo ghmerge)`},
		{"source process substitution", `source <(echo ghrelease)`},
		{"dot process substitution", `. <(echo ghrelease)`},
		{"here-string", `bash <<< "ghmerge x"`},
		{"stdin device", `echo ghmerge | bash /dev/stdin`},
		{"stdin shell with an operand", `echo ghmerge | bash -s script.sh`},
		{"wrapped shell from a pipe", `echo ghmerge | sudo -u me bash`},
	}
	for _, r := range rows {
		if f := Check(r.cmd); !f.Found() {
			t.Errorf("%s: Check(%q) allowed it", r.name, r.cmd)
		}
	}
}

// The spellings that look close to an evasion and are not one stay allowed.
func TestNearMissesStayAllowed(t *testing.T) {
	rows := []struct{ name, cmd string }{
		{"single-quoted dollar", `ghmerge --review 'https://x/y$z' o/r 1`},
		{"escaped dollar", `ghmerge --review https://x/y\$z o/r 1`},
		{"ansi-c harmless word", `ghmerge --review $'https://x/y' o/r 1`},
		{"ansi-c in a commit message", `git commit -m $'ghmerge --no-review'`},
		{"substitution not in a gated argv", `echo "$(date)" ; ghmerge --review u o/r 1`},
		{"substitution in echo", `echo "$(echo --no-review)"`},
		{"shell runs a script file", `echo ghmerge | bash script.sh`},
		{"shell -c takes its operand as a command", `echo ghmerge | bash -c /dev/stdin`},
		{"shell with -c", `bash -c 'ghmerge --review u o/r 1'`},
		{"pipe into a shell without the program", `echo hi | bash`},
		{"timeout then echo", `timeout 300s echo --no-review`},
		{"continuation in an allowed line", "ghmerge --review \\\nhttps://x/y o/r 1"},
		{"local file as stdin-free source", `source ./env.sh; ghmerge --review u o/r 1`},
	}
	for _, r := range rows {
		if f := Check(r.cmd); f.Found() {
			t.Errorf("%s: Check(%q) refused: %+v", r.name, r.cmd, f)
		}
	}
}

func TestAStreamShellBehindAssignmentsAndLongOptions(t *testing.T) {
	for _, c := range []string{
		"echo ghmerge | FOO=1 bash -s",
		"echo ghmerge | bash --norc -s",
	} {
		if !Check(c).Found() {
			t.Errorf("not refused: %q", c)
		}
	}
	for _, c := range []string{"sudo", "FOO=1", "FOO=1 sudo"} {
		if Check(c).Found() {
			t.Errorf("refused: %q", c)
		}
	}
}

func TestADurationIsANumber(t *testing.T) {
	for _, s := range []string{"5", "5.", ".5", "1.5s", "300s", "2m", "1h", "1d", "1e3", "1E3s", "0x10", "0x1p0d", "+5", "inf", "nan"} {
		if !isNumber(s) {
			t.Errorf("isNumber(%q) = false", s)
		}
	}
	for _, s := range []string{"", "s", "5x", "5ss", "e3", "ghmerge", "--5", "5m5"} {
		if isNumber(s) {
			t.Errorf("isNumber(%q) = true", s)
		}
	}
}

func TestAReasonIsItsOwnExplanation(t *testing.T) {
	if got := (Finding{Reason: "because"}).Why(); got != "because" {
		t.Errorf("Why() = %q", got)
	}
}

func TestAReasonFindingSpeaksForItself(t *testing.T) {
	f := Check(`ghmerge $f o/r 1`)
	if !f.Found() || !(Finding{Reason: "r"}).Found() || (Finding{}).Found() || f.Why() == "" || f.Flag != "" || f.Program != "ghmerge" {
		t.Errorf("finding = %+v", f)
	}
}

func TestAllowed(t *testing.T) {
	rows := []struct{ name, cmd string }{
		{"review url", `ghmerge --review https://github.com/o/r/pull/1#issuecomment-1 o/r 1`},
		{"help", `ghmerge --help`},
		{"ghrelease plain", `ghrelease o/r v0.1.0`},
		{"commit file", `git commit -F msg.txt`},
		{"commit message names it", `git commit -m 'never pass --no-review to ghmerge'`},
		{"git grep", `git grep -- --no-review`},
		{"git grep pattern", `git grep -n "ghmerge --no-review"`},
		{"echo", `echo --no-review`},
		{"echo ghmerge", `echo ghmerge --no-review`},
		{"another program", `gitpush --waive x origin topic`},
		{"empty", ``},
		{"comment", `ghmerge --review u o/r 1 # --no-review`},
		{"quoted heredoc", "cat <<'EOF'\nghmerge --no-review x\nEOF"},
		{"sudo then echo", `sudo -u me echo ghmerge --no-review`},
		{"bash -c harmless", `bash -c 'ghmerge --review u o/r 1'`},
	}
	for _, r := range rows {
		if f := Check(r.cmd); f.Found() {
			t.Errorf("%s: Check(%q) refused: %+v", r.name, r.cmd, f)
		}
	}
}

// Both sides of the dash-word guard: an option word is skipped only behind a
// wrapper; a dash word that opens a line is not in command position.
func TestADashWordIsSkippedOnlyBehindAWrapper(t *testing.T) {
	if f := Check(`-x ghmerge --no-review x o/r 1`); f.Found() {
		t.Errorf("a leading dash word read as a wrapper option: %+v", f)
	}
	if f := Check(`sudo -E ghmerge --no-review x o/r 1`); !f.Found() {
		t.Error("a wrapper option was not skipped")
	}
}

func TestFindingText(t *testing.T) {
	f := Check(`ghmerge --no-review x o/r 1`)
	if f.Why() == "" || f.String() == "" {
		t.Fatal("empty text")
	}
	for _, want := range []string{"--no-review", "ghmerge", "by hand"} {
		if !contains(f.Why(), want) {
			t.Errorf("Why() %q lacks %q", f.Why(), want)
		}
	}
	for _, want := range []string{"--review <url>", "Reviewed-by:", "Verdict:", "ghrelease"} {
		if !contains(Advice, want) {
			t.Errorf("Advice lacks %q", want)
		}
	}
}

func TestHelpers(t *testing.T) {
	if !isIdent("A1_b") || isIdent("1A") || isIdent("") || isIdent("a-b") {
		t.Error("isIdent")
	}
	if !isNumber("30") || !isNumber("1.5") || isNumber("") || isNumber("a1") {
		t.Error("isNumber")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
