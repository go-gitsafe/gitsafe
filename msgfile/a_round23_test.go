package msgfile

import (
	"os/exec"
	"strings"
	"testing"
)

// The shapes the round 22 review found admitted, and the guards no test held.
func TestRound23RefusedShapes(t *testing.T) {
	m := r22Shared
	for _, cmd := range []string{
		// the command glued to the option that runs it
		"git rebase --exec='git commit --amend -F " + m + "' main",
		"git rebase -x'git commit --amend -F " + m + "' main",
		"git rebase -x'/usr/bin/git commit --amend -F " + m + "' main",
		"git rebase -x 'true;git commit --amend -F " + m + "' main",
		"git rebase -x 'true&&git-commit --amend -F " + m + "' main",
		"git rebase -x'git-commit --amend -F " + m + "' main",
		"git rebase -x'ghpr o/r create --body-file " + m + "' main",
		"git bisect run sh -lc'git commit -F " + m + "'",
		"mywrapper --cmd='git commit -F " + m + "'", "mywrapper --cmd='ghpr o/r create --body-file " + m + "'",
		"mywrapper 'x|(git commit -F " + m + ")'",
		// an alias whose name and value say nothing of a reader
		"git --config-env=alias.c=V c -F " + m, "git --config-env alias.c=V c -F " + m,
		"git --config-env=ALIAS.c=V c --file " + m, "git -c alias.c=!x c -F " + m,
		// a subcommand the text does not give: -F is read, whichever it is
		`S=merge; git "$S" --squash -F ` + m + " topic", `git "$S" -F ` + m, `git "$S" --file=` + m,
		// an unknown option may have taken the word after it
		`timeout 60 git --bogus x "$S" -F ` + m, `timeout 60 git --bogus x --bare y "$S" -F ` + m,
		// an escape a nested shell turns into the option
		`watch "git commit $'\x2dF' ` + m + `"`,
		// a brace list, or a glob, where the subcommand or the command stands
		"git {commit,-F," + m + "}", "git comm{it,} -F " + m, "(git {commit,--file} " + m + ")",
		"timeout 60 git {commit,-F," + m + "}", "timeout 60 git comm{it,} -F " + m, "git commi? -F " + m,
		"{git,commit,-F," + m + "}", "{git,commit} -F " + m, "timeout 60 {git,commit,-F," + m + "}",
		"{ghpr,o/r,create,--body-file," + m + "}", "mywrapper {git,commit,-F," + m + "}",
		// an alias given through git's environment
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.c GIT_CONFIG_VALUE_0='commit -F " + m + "' git c",
		"GIT_CONFIG_PARAMETERS=\"'alias.c=commit -F " + m + "'\" git c",
		"env GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=ALIAS.c GIT_CONFIG_VALUE_0=commit git c -F " + m,
		"sudo A=b GIT_CONFIG_KEY_0=alias.c GIT_CONFIG_VALUE_0=commit git c -F " + m,
		"export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.c GIT_CONFIG_VALUE_0=commit; git c -F " + m,
		`export "GIT_CONFIG_KEY_0=alias.c" GIT_CONFIG_VALUE_0=commit; git c -F ` + m,
		"mywrapper GIT_CONFIG_KEY_0=alias.c GIT_CONFIG_VALUE_0=commit git c -F " + m,
		// the words xargs reads, where the text shows them
		`xargs git commit <<< "-F ` + m + `"`, `xargs git <<< "commit -F ` + m + `"`,
		`xargs ghpr o/r create --title t <<< "--body-file ` + m + `"`, `xargs mywrapper git commit <<< "-F ` + m + `"`,
		"xargs git commit <<EOF\n-F " + m + "\nEOF", "xargs git commit <<-EOF\n\t-F " + m + "\n\tEOF",
		`xargs "$GIT" commit <<< "-F ` + m + `"`,
		// the text of a message is prose, its neighbours are not
		`timeout 60 git commit -m "some text" -F ` + m, `timeout 60 git commit -F ` + m + ` -m "some text"`,
		`timeout 60 git rebase -m -x "git commit --amend -F ` + m + `" main`,
		`timeout 60 git rebase -xm "git commit --amend -F ` + m + `" main`,
		`timeout 60 git -c alias.c=!sh c -m "git commit -F ` + m + `"`,
		// flags written out here, not taken from the table under test
		"git commit --signoff -F " + m, "git commit --no-verify -F " + m, "git commit --allow-empty -F " + m,
		"git commit --amend -F " + m, "git commit -a -F " + m, "git commit -S -F " + m, "git commit --gpg-sign -F " + m,
		"git tag --annotate -F " + m + " v1", "git tag -a -F " + m + " v1", "git merge --no-ff -F " + m + " topic",
		"git notes add --force -F " + m, "git commit-tree -S -F " + m + " HEAD^{tree}",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted; it reads a file in the scratchpad root", cmd)
		}
	}
}

func TestRound23EverydayCommandsAreAdmitted(t *testing.T) {
	for _, cmd := range []string{
		"git rebase --exec='go test ./...' main", "git rebase -x'go vet ./...' main",
		"git rebase -x 'git commit --amend --no-edit' main",
		"timeout 60 git commit -m x /srv/-F", // a dash after a slash starts no option
		`git "$S" -m x`, `git tag "$V"`, "git config alias.l log",
		"grep -F alias. notes.txt",
		`timeout 60 git commit -m "refuse --file abbreviations"`, `timeout 60 git commit -am "Fix the -F reader"`,
		`brief -n 10 -- git commit --message "Fix the -F reader"`,
		`recur --memory /m --accept x --gate "guard-bash refuses git commit -F in the scratchpad"`,
		"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=user.name GIT_CONFIG_VALUE_0=F git log", "GIT_CONFIG_GLOBAL=/dev/null git commit -F " + r22Own,
		"xargs git add <<< F", "xargs git commit -m x <<< notes", "sudo A=b git commit -m x",
		"grep GIT_CONFIG_KEY_0=alias.c notes.txt", "git log --grep GIT_CONFIG_KEY_0=alias.c",
		"git show HEAD@{1} -F", "git {log,--oneline}", `git "$S" --oneline`,
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q: want it admitted, got %q", cmd, f.Why)
		}
	}
}

// The README states these limits; a change here must change it too.
func TestRound23StatedLimits(t *testing.T) {
	for _, cmd := range []string{
		"$TOOL create --body-file " + r22Shared,
		`O=-F; git commit "$O" ` + r22Shared,
		"git commit -t " + r22Shared,
		`echo "-F ` + r22Shared + `" | xargs git commit`,
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q is refused now (%s): correct the README, which says it is not followed", cmd, f.Why)
		}
	}
	for _, cmd := range []string{
		"git tag $V", "git merge $B", "$GIT commit -F " + r22Own, "git commit -F $F",
		"find . -exec git commit -F " + r22Own + " ;",
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted now: correct the README, which says it is refused", cmd)
		}
	}
}

// A word with no expansion has one reading, so its bytes are scanned once.
func TestRound23OneReadingWithoutAnExpansion(t *testing.T) {
	if got := optionText(`-'F'`); len(got) != 1 || got[0] != "-F" {
		t.Errorf("optionText = %q, want the one reading -F", got)
	}
	if got := optionText("-" + unknown + "F"); len(got) != 2 {
		t.Errorf("optionText = %q, want both readings of an expansion", got)
	}
}

// The option tables against git's own usage text, so that the table is not its
// own oracle: an option both know takes a separate value in both, or in neither.
func TestRound23TablesAgreeWithGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	repo := t.TempDir() // git notes answers -h in a repository only
	if out, err := exec.Command(git, "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for _, sub := range []string{"commit", "tag", "merge", "commit-tree", "notes add", "notes append", "notes copy", "notes merge", "notes remove"} {
		words := strings.Fields(sub)
		o := readerOptions[words[0]]
		cmd := exec.Command(git, append(words, "-h")...)
		cmd.Dir = repo
		out, _ := cmd.CombinedOutput() // -h exits 129
		seen := 0
		for _, line := range strings.Split(string(out), "\n") {
			if !strings.HasPrefix(line, "    -") {
				continue
			}
			// "    -m, --[no-]message <message>   text", "    -n[<n>]   text"
			spec := strings.ReplaceAll(strings.ReplaceAll(line[4:], "[no-]", ""), ", ", ",")
			names, value, _ := strings.Cut(spec, " ")
			names, _, attached := strings.Cut(names, "[")
			// "--fixup [(amend|reword):]commit" has a value; text after one space has not.
			valued := !attached && value != "" && strings.ContainsRune("<[(", rune(value[0]))
			for _, n := range strings.Split(names, ",") {
				if long, ok := strings.CutPrefix(n, "--"); ok {
					if next, known := o.long[long]; known {
						seen++
						if next != valued {
							t.Errorf("git %s --%s: the table says a separate value is %v, git prints %q", sub, long, next, line)
						}
					} else {
						t.Logf("git %s --%s is not in the table, so it is refused: %q", sub, long, line)
					}
					continue
				}
				if len(n) != 2 || n == "-F" {
					continue
				}
				got := [3]bool{strings.Contains(o.valued, n[1:]), strings.Contains(o.attached, n[1:]), strings.Contains(o.flags, n[1:])}
				want := [3]bool{valued, attached && !valued, !attached && !valued}
				if got != [3]bool{} {
					seen++
					if got != want {
						t.Errorf("git %s %s: the table says valued/attached/flag %v, git prints %q", sub, n, got, line)
					}
				} else {
					t.Logf("git %s %s is not in the table, so it is refused: %q", sub, n, line)
				}
			}
		}
		if seen == 0 {
			t.Errorf("git %s -h: no option read from %q", sub, out)
		}
	}
}
