package waiveflag

import (
	"testing"

	"github.com/go-gitsafe/gitsafe/waiveenv"
)

// resolved runs only the first layer (the program-resolving scan): the token
// layer would refuse every row that spells a flag, and hide a regression in it.
func resolved(cmd string) Finding { return resolve(waiveenv.Words(cmd)) }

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
		f := resolved(r.cmd)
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
		{"ansi-c unicode", "ghmerge $'" + string(rune(92)) + "u002d" + string(rune(92)) + "u002dno-review' x o/r 1"},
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
		{"substitution not in a gated argv", `echo "$(date)" ; ghmerge --review u o/r 1`},
		{"shell runs a script file", `echo ghmerge | bash script.sh`},
		{"shell -c takes its operand as a command", `echo ghmerge | bash -c /dev/stdin`},
		{"shell with -c", `bash -c 'ghmerge --review u o/r 1'`},
		{"pipe into a shell without the program", `echo hi | bash`},
		{"continuation in an allowed line", "ghmerge --review \\\nhttps://x/y o/r 1"},
		{"local file as stdin-free source", `source ./env.sh; ghmerge --review u o/r 1`},
	}
	for _, r := range rows {
		if f := Check(r.cmd); f.Found() {
			t.Errorf("%s: Check(%q) refused: %+v", r.name, r.cmd, f)
		}
	}
}

// The second layer: a flag or a waiver variable name held as a token is refused
// whatever the program in front of it, and each row fails without the rule.
func TestATokenIsRefusedUnderAnyProgram(t *testing.T) {
	for _, c := range []string{
		`echo --no-review > f`,
		`echo --no-review >> f`,
		`echo --no-review 2>&1 &>f`,
		`git commit -m 'never pass --no-review to ghmerge'`,
		`git commit -m $'ghmerge --no-review'`,
		`git -c alias.x='!y' commit -m 'm' --waive`,
		`git submodule foreach --waive`,
		`rg --pre sh --waive`,
		`git grep -O --waive`,
		`gitpush --issues-waiver x origin topic`,
		`timeout 300s echo --no-review`,
		`sudo echo --no-review`,
		`ghmerge {--no-review,reason} o/r 1`,
		`g=ghmerge; $g --no-review x o/r 1`,
		`echo 'ghmerge --no-review x' | bash -o pipefail`,
		`echo BUILDSCAN_SKIP > f`,
		`printf -v MODTIDY_WAIVE 1`,
		`export {BUILDSCAN_SKIP,X}=1`,
		`n=BUILDSCAN_SKIP; export "$n=1"`,
		`env -S 'X_WAIVER=1 gitpush'`,
	} {
		f := Check(c)
		if !f.Found() {
			t.Errorf("allowed: %q", c)
		}
		if f.Flag == "" && f.Reason == "" {
			t.Errorf("no explanation: %q", c)
		}
	}
	if !contains(Check(`echo BUILDSCAN_SKIP > f`).Why(), "waiver variable") {
		t.Error("a variable name is refused without its explanation")
	}
	if f := Check(`echo --waive > f`); f.Flag != "--waive" || f.Program == "" || !contains(f.String(), "--waive") {
		t.Errorf("finding = %+v", f)
	}
}

// The third layer, on a line that names ghmerge or ghrelease: what this guard
// cannot read statically is refused, one row per construct.
func TestAnOpaqueConstructOnAGatedLineIsRefused(t *testing.T) {
	for _, c := range []string{
		`eval "$x"; ghmerge o/r 1`,
		`x=1; bash -c "$x"; ghmerge o/r 1`,
		`eval "${p@P}"; ghmerge o/r 1`,
		`$g o/r 1; ghmerge o/r 1`,
		`gh${g} o/r 1; ghmerge o/r 1`,
		`$(echo x) o/r 1; ghmerge o/r 1`,
		`=zshname o/r 1; ghmerge o/r 1`,
		`gh* o/r 1; ghmerge o/r 1`,
		`gh{a,b} o/r 1; ghmerge o/r 1`,
		`gh{1..2} o/r 1; ghmerge o/r 1`,
		`>/dev/null $g; ghmerge o/r 1`,
		`2>&1 $g; ghmerge o/r 1`,
		`> /dev/null $g; ghmerge o/r 1`,
		`A=1 $g; ghmerge o/r 1`,
		`f(){ "$@"; }; ghmerge o/r 1`,
		`env "$X" ghmerge o/r 1`,
		`xargs "$X"; ghmerge o/r 1`,
		`find . -exec "$X" ; ghmerge o/r 1`,
		`bash <(echo hi); ghmerge o/r 1`,
		`cat >(wc); ghmerge o/r 1`,
		`ghmerge o/r 1 ghmerge?`,
		`ghmerge o/r 1 gh[m]erge`,
	} {
		if f := Check(c); !f.Found() || f.Reason == "" {
			t.Errorf("not refused with a reason: %q: %+v", c, f)
		}
	}
	for _, c := range []string{
		`cd "$D" && ghmerge --review u o/r 1`,
		`ls *.go; ghmerge --review u o/r 1`,
		`[ -f x ] && ghmerge --review u o/r 1`,
		`[[ -f x ]] && ghmerge --review u o/r 1`,
		`ghmerge --review u o/r 1 > /dev/null`,
		`>/dev/null ghmerge --review u o/r 1`,
		`A=1 ghmerge --review u o/r 1`,
		`echo "$x"`,
		`eval "$x"`,
	} {
		if f := Check(c); f.Found() {
			t.Errorf("refused: %q: %+v", c, f)
		}
	}
}

func TestAStreamShellBehindAssignmentsAndLongOptions(t *testing.T) {
	for _, c := range []string{
		"echo ghmerge | FOO=1 bash -s",
		"echo ghmerge | bash --norc -s",
		"echo ghmerge | bash -o pipefail",
		"echo ghmerge | bash +o pipefail",
		"echo ghmerge | bash -O extglob",
		"echo ghmerge | bash +O extglob",
		"echo ghmerge | bash --rcfile x",
		"echo ghmerge | bash --init-file x",
	} {
		if !Check(c).Found() {
			t.Errorf("not refused: %q", c)
		}
	}
	for _, c := range []string{"sudo", "FOO=1", "FOO=1 sudo", "echo ghmerge | bash -o pipefail script.sh", "echo ghmerge | bash -O extglob script.sh", "echo ghmerge | sh -o pipefail script.sh"} {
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
		{"empty", ``},
		{"comment", `ghmerge --review u o/r 1 # --no-review`},
		{"longer option names", `ghmerge --no-review-x --waived --issues-waivers x o/r 1`},
		{"a name that is no waiver variable", `echo MY_SKIPPED_X lowercase_SKIP FOO_SKIPS`},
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
	if f := resolved(`-x ghmerge --no-review x o/r 1`); f.Found() {
		t.Errorf("a leading dash word read as a wrapper option: %+v", f)
	}
	if f := resolved(`sudo -E ghmerge --no-review x o/r 1`); !f.Found() {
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
