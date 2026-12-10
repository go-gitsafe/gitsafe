package msgfile

import (
	"sort"
	"testing"
)

const evasionCwd = "/x/claude-1/scratchpad"
const evasionMsg = evasionCwd + "/m.txt"

// mustRefuse are texts Check has to refuse: each reads a message file directly
// in a scratchpad root. They are the ABSOLUTE oracle of FuzzCheck (its other one
// only compares a refused text with its wrappings, and returns when a text is
// allowed, so an evasion put back is skipped there) and the rows of
// TestEveryGlobalOptionAndWrapperIsRead.
func mustRefuse() []string {
	var out []string
	commit := " commit -F " + evasionMsg
	// every git global option that takes a value, as the next word and with `=`.
	for _, o := range []string{"--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--attr-source"} {
		out = append(out, "git "+o+" v"+commit, "git "+o+"=v"+commit)
	}
	out = append(out, "git -c a=b"+commit, "git -C "+evasionCwd+commit,
		"git --exec-path=/x"+commit, "git --list-cmds=main"+commit)
	// the options with no value, and the unknown one that is refused.
	for _, o := range []string{"-p", "-P", "--paginate", "--no-pager", "--no-replace-objects", "--no-lazy-fetch",
		"--no-optional-locks", "--no-advice", "--bare", "--literal-pathspecs", "--glob-pathspecs",
		"--noglob-pathspecs", "--icase-pathspecs", "--exec-path"} {
		out = append(out, "git "+o+commit)
	}
	out = append(out, "git --not-an-option v"+commit, "git -X"+commit)
	// wrappers: the GNU-prefixed names and the privilege and session ones.
	for _, p := range []string{"gtimeout 5", "genv", "gnice -n 5", "gnohup", "gstdbuf -o0", "gxargs",
		"doas -u root", "setsid", "ionice -c 3", "unbuffer"} {
		out = append(out, p+" git"+commit)
	}
	// a command this check does not know, given a reader and a scratch file.
	out = append(out, "mywrap git"+commit, "mywrap -- ghpr o/r 1 create --body-file "+evasionMsg,
		"mywrap -f="+evasionMsg+" git tag -F x")
	// round 18: a reader a wrapper hides, whatever the wrapper and its arity.
	q := "'git commit -F " + evasionMsg + "'"
	for _, p := range []string{"watch -n 1 ", "flock l -c ", "script -q -c ", "su me -c ", "tmux new-window ",
		"parallel ::: ", "nix-shell --run ", "sg grp ", "mywrap sh -c "} {
		out = append(out, p+q)
	}
	out = append(out, "script -q -c "+q+" /dev/null",
		"brief git commit --allow-empty -F "+evasionMsg, "brief -n 4 git commit -F "+evasionMsg+" -- path",
		"ionice -c 3 -t git commit -F "+evasionMsg, "ionice -c 3 -t ghissue o/r 1 comment --body-file "+evasionMsg,
		"gxargs -i git commit -F "+evasionMsg, "xargs -0i git commit -F "+evasionMsg,
		"git --shallow-file x \"$S\" -F "+evasionMsg, "git --shallow-file x commit -F "+evasionMsg,
		"git --no-literal-pathspecs commit -F "+evasionMsg,
		"=git commit -F "+evasionMsg, "git-commit -F "+evasionMsg)
	sort.Strings(out)
	return out
}

func TestEveryGlobalOptionAndWrapperIsRead(t *testing.T) {
	for _, s := range mustRefuse() {
		if f := Check(s, evasionCwd, "/h"); !f.Found() {
			t.Errorf("%q is allowed; it reads a file in the scratchpad root", s)
		}
	}
}

// TestKnownGlobalOptionsAreNotRefusedForThemselves: the fail-closed list refuses
// an unknown option, not a known one, and a commit that names no file passes.
func TestKnownGlobalOptionsAreNotRefusedForThemselves(t *testing.T) {
	for _, s := range []string{
		"git --super-prefix v commit -m s", "git --attr-source=v commit -m s", "git --no-pager status",
		"git -c a=b commit -m s", "git --exec-path", "git --version",
		"mywrap git commit -m s " + evasionMsg, "grep git " + evasionMsg, "cat " + evasionMsg,
		"mywrap git status", "git --shallow-file x commit -m s", "git --no-literal-pathspecs commit -m s",
	} {
		if f := Check(s, evasionCwd, "/h"); f.Found() {
			t.Errorf("%q is refused (%s)", s, f.Why)
		}
	}
}
