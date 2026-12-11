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
	// round 19, the allowlist: shapes both round-18 reviews found, and the
	// classes they stand for.
	sp, m := evasionCwd, evasionMsg
	for _, p := range []string{"watch -n 1 ", "su me -c ", "flock l -c "} {
		out = append(out, p+"'cd "+sp+" && git commit -F m.txt'", p+"'git -C "+sp+" commit -F m.txt'")
	}
	out = append(out,
		// spellings of the path that no literal check reads
		"git commit -F /x/claude-1/scratch\"pad\"/m.txt", `git commit -F /x/claude-1/scratch\pad/m.txt`,
		"git commit -F /x/claude-1/scratch*/m.txt", "git commit -F /x/claude-1/scratchpad/m.tx?",
		"git commit -F "+m+">/dev/null", "git commit -F"+m, "SP="+sp+"; git commit -F$SP/m.txt",
		"git commit -F ~/scratchpad/m.txt", "HOME=/x/claude-1; git commit -F ~/scratchpad/m.txt",
		"git commit -F ./m.txt", "git commit -F m.txt", "git commit -F "+sp+"/../scratchpad/m.txt",
		"cd "+sp+" && git commit -F ./m.txt", "cd "+sp+"; git commit -F ~-/m.txt",
		"pwsh -Command 'git commit -F "+m+"'",
		// git as a wrapper
		"git rebase -x 'git commit -F "+m+"' HEAD~1", "git -c alias.z='!git commit -F "+m+"' z",
		"git -c alias.z=commit z -F "+m, "git submodule foreach 'git commit -F "+m+"'",
		"git bisect run sh -c 'git commit -F "+m+"'",
		// unknown or abbreviated options of a reader
		"git commit --fil="+m, "git commit --fi "+m, "git commit --mess -- -F m", "git commit --mess x -F "+m,
		"git commit {-F,"+m+"}", "git --end-of-options commit -F "+m, "git commit --unknown -F "+m,
		// a function, a positional operand, a pipe into a reader
		"f() { git commit -F \"$1\"; }; f "+m, "sh -c 'git commit -F \"$@\"' x "+m,
		"echo "+m+" | xargs git commit -F", "echo "+m+" | xargs -I{} git commit -F {}",
		// aliases
		"alias gc='git commit'; gc -F "+m, "alias -g MF="+m+"; git commit -F MF",
		// the command word itself
		"G=git; $G commit -F "+m, "${GIT:-git} commit -F "+m, "/usr/bin/gi[t] commit -F "+m,
		"'git' commit -F "+m, "\"git\" commit -F "+m, `g\it commit -F `+m,
		// the other readers, behind a wrapper or with a path the check cannot read
		"env ghrelease o/r 1 v1 --notes-file "+m, "ghpr o/r create --body-file $M", "ghpr o/r create --body-file ~/m.md",
		"ghadvisory o/r edit 1 --body-file m.md", "ghissue o/r --new --body-file=./m.md",
		"git merge -F "+m+" topic", "git notes add -F "+m, "git commit-tree -F "+m+" HEAD^{tree}",
		"git tag -a v1 -F "+m)
	sort.Strings(out)
	return out
}

// normalCwd is a working directory a command normally runs in: a clone under
// the durable root, far from any scratchpad.
const normalCwd = "/h/Documents/VCS/GIT/localhost/repo"

// mustAllow are everyday commands the allowlist has to let through: the
// false-positive rate is the other half of the design, and it is measured here.
func mustAllow() []string {
	return []string{
		"git commit -F /h/Documents/VCS/GIT/localhost/msg.txt",
		"git commit -F /h/Documents/VCS/GIT/localhost/repo/.git/msg.txt",
		"git commit --file=/h/Documents/VCS/GIT/localhost/msg.txt",
		"git commit -aF /h/Documents/VCS/GIT/localhost/msg.txt",
		"git commit -S -F /h/Documents/VCS/GIT/localhost/msg.txt",
		"git commit -F /h/Documents/VCS/GIT/localhost/msg.txt --amend",
		"git commit -m 'fix the parser'", "git commit -am wip", "git commit --amend --no-edit",
		"git commit -F -", "git commit --allow-empty -m x",
		"git -c user.name=x commit -m x", "git -C /h/Documents/VCS/GIT/localhost/repo commit -m x",
		"git tag -a v1.2.3 -m release", "git tag -F /h/Documents/VCS/GIT/localhost/tag.txt v1",
		"git tag -l", "git tag --list 'v1*'",
		"ghpr go-gitsafe/gitsafe create --body-file /h/Documents/VCS/GIT/localhost/body.md",
		"ghissue go-gitsafe/gitsafe --new --body-file /h/Documents/VCS/GIT/localhost/body.md",
		"ghrelease go-gitsafe/gitsafe 1 v1.0.0 --notes-file /h/Documents/VCS/GIT/localhost/notes.md",
		"ghpr go-gitsafe/gitsafe 218 view", "ghissue go-gitsafe/gitsafe 12 comment --body x",
		"git status", "git status --short", "git log --oneline -5", "git diff --stat", "git add -A",
		"git add -A && git status", "git push origin main", "git fetch --all", "git rebase main",
		"git merge --ff-only topic", "git checkout -b topic", "git stash", "git bisect start",
		"git submodule update --init", "git notes list", "git remote -v",
		"go test ./...", "go build ./cmd/x", "go vet ./msgfile/", "gofmt -l .", "make test", "npm run build",
		"ls -la", "cat README.md", "grep -rn commit .", "echo done", "echo 'git commit -F /x/claude-1/scratchpad/m.txt'",
		"cd /h/Documents/VCS/GIT/localhost/repo && git status", "mkdir -p /h/Documents/VCS/GIT/localhost/x",
		"env FOO=1 go test ./...", "time go test ./...", "timeout 60 go test ./...", "xargs -n 1 echo",
		"bash script.sh", "sh -c 'echo hi'", "ls | wc -l", "true", "git help commit", "man git-commit",
		"git --version", "git --no-pager log -1", "prwait -repo go-gitsafe/gitsafe 218",
		"watch -n 1 date", "tmux new-window", "nice -n 5 go build ./...",
	}
}

func TestEveryGlobalOptionAndWrapperIsRead(t *testing.T) {
	// from the scratchpad root and from a normal directory: the verdict must not
	// depend on where the command runs (round-18 tests ran only from the root, so
	// every relative or cd-based shape was refused for the wrong reason).
	for _, cwd := range []string{evasionCwd, normalCwd} {
		for _, s := range mustRefuse() {
			if f := Check(s, cwd, "/h"); !f.Found() {
				t.Errorf("%q is allowed from %s; it reads a file in the scratchpad root", s, cwd)
			}
		}
	}
}

func TestEverydayCommandsAreAllowed(t *testing.T) {
	for _, cwd := range []string{evasionCwd, normalCwd} {
		for _, s := range mustAllow() {
			if f := Check(s, cwd, "/h"); f.Found() {
				t.Errorf("%q is refused from %s: %s", s, cwd, f.String())
			}
		}
	}
	t.Logf("mustAllow: %d commands, mustRefuse: %d", len(mustAllow()), len(mustRefuse()))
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
