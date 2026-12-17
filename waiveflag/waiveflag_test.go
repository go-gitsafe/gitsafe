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
