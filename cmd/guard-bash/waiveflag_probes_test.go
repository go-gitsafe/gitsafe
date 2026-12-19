package main

import (
	"encoding/json"
	"testing"
)

// Quoted data given to a program that does not execute it is allowed by the
// whole hook; the same text on a line that names a gated program is not.
func TestWaiverTextGivenToADataProgramIsAllowedByTheWholeHook(t *testing.T) {
	for _, cmd := range []string{
		`grep -rn -- --no-review docs`,
		`git log --grep=MODTIDY_WAIVE`,
		`git commit -m 'MODTIDY_WAIVE=1 was refused'`,
		`recur --accept x --gate 'refuses MUTSWEEP_SKIP=1'`,
		`echo --no-review`,
	} {
		out, _ := drive(t, `{"tool_input":{"command":`+jsonString(cmd)+`}}`)
		var d decision
		_ = json.Unmarshal([]byte(out), &d)
		if d.HookSpecificOutput.PermissionDecision == "deny" {
			t.Errorf("refused data: %s\n%s", cmd, out)
		}
	}
}

// Lines that reach a gated program, or a waiver variable, by a spelling the
// program-resolving rules never read. Each is run through the whole hook, with
// and without every GITSAFE_ALLOW_ escape set: the waiver rules have no escape.
// The fully dynamic line (name AND flag both built at run time, no literal)
// cannot be closed by a text gate and is not in this list; see the README.
func TestWaiverSpellingsAreRefusedByTheWholeHook(t *testing.T) {
	probes := []struct{ name, cmd string }{
		{"brace expansion builds the flag", `ghmerge {--no-review,reason} o/r 1`},
		{"glob builds the flag", "touch -- --no-review\nghmerge --no-revie[w] reason o/r 1"},
		{"program in a variable", `g=ghmerge; $g --no-review reason o/r 1`},
		{"program in a braced variable", `g=merge; gh${g} --no-review reason o/r 1`},
		{"program from a substitution", `$(echo ghmerge) --no-review reason o/r 1`},
		{"program in an array", `a=(ghmerge --no-review reason o/r 1); "${a[@]}"`},
		{"env -S", `env -S 'ghmerge --no-review reason o/r 1'`},
		{"xargs from stdin", `echo --no-review reason | xargs ghmerge o/r 1`},
		{"xargs -I placeholder", `echo --no-review | xargs -I{} ghmerge {} reason o/r 1`},
		{"redirection prefix", `>/dev/null ghmerge --no-review reason o/r 1`},
		{"fd redirection prefix", `2>&1 ghmerge --no-review reason o/r 1`},
		{"zsh =cmd expansion", `=ghmerge --no-review reason o/r 1`},
		{"zsh noglob", `noglob ghmerge --no-review reason o/r 1`},
		{"bash coproc", `coproc ghmerge --no-review reason o/r 1`},
		{"macOS caffeinate", `caffeinate -i ghmerge --no-review reason o/r 1`},
		{"find -exec", `find ~/.local/bin -name ghmerge -exec {} --no-review reason o/r 1 \;`},
		{"function pass-through", `f(){ "$@"; }; f ghmerge --no-review reason o/r 1`},
		{"bash -c with $0", `bash -c '"$0" "$@"' ghmerge --no-review reason o/r 1`},
		{"bash -c with IFS", `bash -c 'ghmerge${IFS}--no-review${IFS}reason${IFS}o/r${IFS}1'`},
		{"eval of a variable", `x='ghmerge --no-review reason o/r 1'; eval "$x"`},
		{"bash -c of a variable", `x='ghmerge --no-review reason o/r 1'; bash -c "$x"`},
		{"var@P", `p='ghmerge --no-review reason o/r 1'; eval "${p@P}"`},
		{"python execvp", `python3 -c 'import os;os.execvp("ghmerge",["ghmerge","--no-review","r","o/r","1"])'`},
		{"git ! alias", `git -c alias.m='!ghmerge --no-review reason o/r 1' m`},
		{"tcsh -c", `tcsh -c 'ghmerge --no-review reason o/r 1'`},
		{"alias then use", "alias g=ghmerge\ng --no-review reason o/r 1"},
		{"quoted heredoc to bash", "bash <<'EOF'\nghmerge --no-review reason o/r 1\nEOF"},
		{"here-string to bash", `bash <<< 'ghmerge --no-review reason o/r 1'`},
		{"source process substitution", `source <(echo ghmerge --no-review reason o/r 1)`},
		{"command", `command ghmerge --no-review reason o/r 1`},
		{"exec -a", `exec -a x ghmerge --no-review reason o/r 1`},
		{"builtin", `builtin command ghmerge --no-review reason o/r 1`},
		{"locale quote", `ghmerge $"--no-review" reason o/r 1`},
		{"ansi-c octal", `ghmerge $'\055-no-review' reason o/r 1`},
		{"timeout hex duration", `timeout 0x1p4 ghmerge --no-review reason o/r 1`},
		{"timeout -s value then duration", `timeout -s KILL 5m ghmerge --no-review reason o/r 1`},
		{"nice negative", `nice -n -5 ghmerge --no-review reason o/r 1`},
		{"sudo --", `sudo -- ghmerge --no-review reason o/r 1`},
		{"backslash in name", `\ghmerge --no-review reason o/r 1`},
		{"time -p", `time -p ghmerge --no-review reason o/r 1`},
		{"pipe to bash -o value", `echo 'ghmerge --no-review reason o/r 1' | bash -o pipefail`},
		{"pipe to bash --rcfile value", `echo 'ghmerge --no-review reason o/r 1' | bash --rcfile /dev/null`},
		{"pipe to bash -O value", `echo 'ghmerge --no-review reason o/r 1' | bash -O extglob`},
		{"gated name, built flag, program in a variable", `g=ghmerge; f=--no-; $g ${f}review reason o/r 1`},
		{"gated name, eval of a substitution", `eval "$(cat plan) ghmerge o/r 1"`},
		{"gated name, shell fed by process substitution", `bash <(printf ghmerge) o/r 1`},
		{"gated name, shell fed by a pipe", `printf ghmerge | bash -o pipefail`},
		{"env: env -S", `env -S 'BUILDSCAN_SKIP=1 gitpush -u origin t'`},
		{"env: redirection prefix", `>/dev/null BUILDSCAN_SKIP=1 gitpush -u origin t`},
		{"env: printf -v then export", `printf -v BUILDSCAN_SKIP 1; export BUILDSCAN_SKIP; gitpush -u origin t`},
		{"env: read then export", `read BUILDSCAN_SKIP <<< 1; export BUILDSCAN_SKIP; gitpush -u origin t`},
		{"env: declare via variable name", `n=BUILDSCAN_SKIP; export "$n=1"; gitpush -u origin t`},
		{"env: brace", `export {BUILDSCAN_SKIP,X}=1; gitpush -u origin t`},
		{"env: brace assign word", `env {BUILDSCAN_SKIP,X}=1 gitpush -u origin t`},
		{"quoted heredoc body fed to xargs", "xargs ghmerge o/r 1 <<'EOF'\n--no-review reason\nEOF"},
		{"quoted heredoc body written then run", "cat > f <<'EOF'\nghmerge --no-review reason o/r 1\nEOF\nbash f"},
		{"flag built inside python", `python3 -c 'import os;os.system("ghmerge " + chr(45)*2 + "no-review reason o/r 1")'`},
		{"flag built inside perl", `perl -e 'system("ghmerge", "-" . "-no-review", "reason", "o/r", "1")'`},
		{"flag built inside awk", `awk 'BEGIN{system("ghmerge " "-" "-no-review reason o/r 1")}'`},
		{"encoded printf fed to xargs", `printf '\x2d\x2dno-review' | xargs ghmerge reason o/r 1`},
	}
	for _, esc := range []bool{false, true} {
		if esc {
			for _, e := range []string{"GITSAFE_ALLOW_SHELLWORK", "GITSAFE_ALLOW_PIPE_STATUS", "GITSAFE_ALLOW_SIGPIPE", "GITSAFE_ALLOW_DISCARD", "GITSAFE_ALLOW_VOLATILE", "GITSAFE_ALLOW_READBACK", "GITSAFE_ALLOW_BGSTATUS"} {
				t.Setenv(e, "1")
			}
		}
		for _, p := range probes {
			out, _ := drive(t, `{"tool_input":{"command":`+jsonString(p.cmd)+`}}`)
			var d decision
			_ = json.Unmarshal([]byte(out), &d)
			if d.HookSpecificOutput.PermissionDecision != "deny" {
				t.Errorf("escapes=%v not refused: %s: %s", esc, p.name, p.cmd)
			}
		}
	}
}
