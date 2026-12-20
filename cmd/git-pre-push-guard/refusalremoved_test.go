package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/ghbudget"
)

// rrRepo makes a bare remote and a clone of it with one commit on main that is
// pushed, then a branch "topic" on which the tests make their commits. Real git
// throughout: the judge reads real commits. The user's own git config and hooks
// are out of the way (an agent's machine has a mutsweep hook of its own).
func rrRepo(t *testing.T) (work, remote string) {
	t.Helper()
	return rrRepoFormat(t, "sha1")
}

// rrRepoFormat is rrRepo with the object format named, so that a SHA-256
// repository (whose all-zero id has 64 digits) is judged too.
func rrRepoFormat(t *testing.T, format string) (work, remote string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "A")
	t.Setenv("GIT_AUTHOR_EMAIL", "a@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "A")
	t.Setenv("GIT_COMMITTER_EMAIL", "a@example.invalid")
	t.Setenv("GIT_EDITOR", "true")
	// The real question to the remote, against the local bare repository: the
	// package's other tests stub it out so as to need no network.
	saved := remoteTips
	remoteTips = realRemoteTips
	t.Cleanup(func() { remoteTips = saved })
	base := t.TempDir()
	remote = filepath.Join(base, "remote.git")
	work = filepath.Join(base, "work")
	rrGit(t, base, "init", "-q", "--object-format="+format, "--bare", "-b", "main", remote)
	rrGit(t, base, "init", "-q", "--object-format="+format, "-b", "main", work)
	rrGit(t, work, "remote", "add", "origin", remote)
	rrWrite(t, work, "README", "r\n")
	rrWrite(t, work, "sub/s.txt", "s\n")
	rrGit(t, work, "add", "-A")
	rrGit(t, work, "commit", "-qm", "first")
	rrGit(t, work, "push", "-q", "origin", "main")
	rrGit(t, work, "checkout", "-qb", "topic")
	t.Chdir(work)
	return work, remote
}

func rrWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rrGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// rrShell runs a script with a real bash, as an agent's Bash tool does.
func rrShell(t *testing.T, dir, script string) {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash: %v\n%s\n--- script ---\n%s", err, out, script)
	}
}

var rrN int

// rrStage stages one fresh change, so that the script has something to commit.
func rrStage(t *testing.T, work string) {
	t.Helper()
	rrN++
	rrWrite(t, work, fmt.Sprintf("f%d.txt", rrN), "x\n")
	rrGit(t, work, "add", "-A")
}

// rrJudge judges the push of topic as a new branch, as the hook is called.
func rrJudge(t *testing.T, agent bool) (int, string) {
	t.Helper()
	session := ""
	if agent {
		session = "a-session"
	}
	t.Setenv(ghbudget.SessionEnv, session)
	tip := rrGit(t, ".", "rev-parse", "topic")
	refs := "refs/heads/topic " + tip + " refs/heads/topic " + strings.Repeat("0", len(tip)) + "\n"
	return rrJudgeRefs(t, refs)
}

// rrJudgeRefs judges a ref list as git writes it to the hook, for the push to
// the real remote of the repository (a path, which the hook is given as its URL).
func rrJudgeRefs(t *testing.T, refs string) (int, string) {
	t.Helper()
	url := rrGit(t, ".", "config", "remote.origin.url")
	var errb bytes.Buffer
	code := judgeRefusalRemoved([]string{"origin", url}, []byte(refs), &errb)
	return code, errb.String()
}

const rrT = "Refusal-Removed: g.go:F: why"

// Each shape of the review of the shell-text design (pull request 242) ends in a
// real commit made by a real bash; the push is then judged on that commit.
func TestARefusalRemovedTrailerIsRefusedWhateverMadeTheCommit(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		script string
	}{
		{"1 backslash-newline -m", nil, "git add -A && \\\n  git commit -qm fix -m '" + rrT + "'"},
		{"1 backslash-newline -F", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "git add -A && \\\n  git commit -qF msg.txt"},
		{"1 unindented continuation", nil, "git commit -qm fix \\\n-m '" + rrT + "'"},
		{"2 echo >> msg.txt", map[string]string{"msg.txt": "fix\n\n"}, "echo '" + rrT + "' >> msg.txt && git commit -qF msg.txt"},
		{"2 printf > msg.txt", nil, "printf '%s\\n' fix '' '" + rrT + "' > msg.txt && git commit -qF msg.txt"},
		{"2 interpret-trailers", map[string]string{"msg.txt": "fix\n"}, "git interpret-trailers --in-place --trailer '" + rrT + "' msg.txt && git commit -qF msg.txt"},
		{"3 apostrophe in an unquoted heredoc", nil, "cat > msg.txt <<EOF\nfix: don't panic\n\n" + rrT + "\nEOF\ngit commit -qF msg.txt"},
		{"4 if", nil, "if git commit -qm fix -m '" + rrT + "'; then true; fi"},
		{"4 brace group", nil, "{ git commit -qm fix -m '" + rrT + "'; }"},
		{"4 negation", nil, "! git commit -qm fix -m '" + rrT + "' || true"},
		{"5 subshell cd leaks", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "(cd sub && true) && git commit -qF msg.txt"},
		{"5 cd then cd -", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "cd sub && cd - >/dev/null && git commit -qF msg.txt"},
		{"5 pushd popd", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "pushd sub >/dev/null && popd >/dev/null && git commit -qF msg.txt"},
		{"6 ANSI-C -m", nil, "git commit -qm fix -m $'" + rrT + "'"},
		{"6 ANSI-C whole message", nil, "git commit -qm $'fix\\n\\n" + rrT + "'"},
		{"7 redirection before -m", nil, "git commit -q 2>&1 -m fix -m '" + rrT + "'"},
		{"7 --m=", nil, "git commit -q -m fix --m='" + rrT + "'"},
		{"variable in -m", nil, "M='" + rrT + "'; git commit -qm fix -m \"$M\""},
		{"command substitution", map[string]string{"msg.txt": rrT + "\n"}, "git commit -qm fix -m \"$(cat msg.txt)\""},
		{"variable in the path", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "git commit -qF \"$PWD/msg.txt\""},
		{"file read from stdin", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "git commit -qF - < msg.txt"},
		{"pipe into -F -", nil, "printf 'fix\\n\\n%s\\n' '" + rrT + "' | git commit -qF -"},
		{"merge -m", nil, "git checkout -q -b side && echo s > side.txt && git add side.txt && git commit -qm side && git checkout -q topic && echo m > m.txt && git add m.txt && git commit -qm main2 && git merge -q --no-ff -m fix -m '" + rrT + "' side"},
		{"amend", nil, "git commit -qm fix && git commit -q --amend -m fix -m '" + rrT + "'"},
		{"amend --no-edit keeps the message", map[string]string{"msg.txt": "fix\n\n" + rrT + "\n"}, "git commit -qF msg.txt && echo more >> README && git commit -qa --amend --no-edit"},
		{"cherry-pick", nil, "git checkout -q -b other && git commit -q --allow-empty -m fix -m '" + rrT + "' && git checkout -q topic && git cherry-pick other"},
		{"rebase keeps the message", nil, "git checkout -q -b other && git commit -q --allow-empty -m fix -m '" + rrT + "' && git checkout -q main && echo m > m.txt && git add m.txt && git commit -qm main2 && git checkout -q other && git rebase -q main && git checkout -q -B topic other"},
		{"editor", nil, "printf 'fix\\n\\n%s\\n' '" + rrT + "' > .git/ed.txt && GIT_EDITOR='cp .git/ed.txt' git commit -q"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			work, _ := rrRepo(t)
			for name, body := range c.files {
				rrWrite(t, work, name, body)
			}
			rrStage(t, work)
			rrShell(t, work, c.script)
			code, said := rrJudge(t, true)
			if code != 1 {
				t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
			}
			for _, want := range []string{"refusing to push", rrT, "restore the refusal", "beside the old one", "mutate#90", "git commit --amend"} {
				if !strings.Contains(said, want) {
					t.Errorf("the refusal does not say %q:\n%s", want, said)
				}
			}
			head := rrGit(t, work, "rev-parse", "topic")
			if !strings.Contains(said, head) && !strings.Contains(said, "  Refusal-Removed:") {
				t.Errorf("the refusal names no commit:\n%s", said)
			}
		})
	}
}

// Nothing is committed with a trailer here, so nothing is refused, whatever the
// command says.
func TestACommandThatOnlyMentionsAnAnswerIsNotRefused(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		script string
	}{
		{"8 backticks inside single quotes", nil, "echo 'refuse `git commit -m \"Refusal-Removed: x\"`'"},
		{"8 unquoted heredoc document", nil, "cat > doc.md <<EOF\nrun:\ngit commit -m 'Refusal-Removed: x'\nEOF"},
		{"9 clean -F beside an indented example", map[string]string{"ok.txt": "fix\n"}, "cat > N.md <<'EOF' && git add N.md && git commit -qF ok.txt\n    Refusal-Removed: <file>:<func>: <reason>\nEOF"},
		{"10 wrapped sentence", nil, "git commit -q --allow-empty -m 'Document the rule" + "\nRefusal-Removed: trailer, which only counts in the last" + "\nparagraph of a message'"},
		{"10 indented example above the last paragraph", nil, "git commit -q --allow-empty -m 'Document the rule' -m '    " + rrT + "' -m 'Co-Authored-By: X <x@example.invalid>'"},
		{"stray paragraph above the trailer block", nil, "git commit -q --allow-empty -m 'fix' -m '" + rrT + "' -m 'Signed-off-by: X <x@example.invalid>'"},
		{"a clean commit", nil, "git commit -qm fix"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			work, _ := rrRepo(t)
			for name, body := range c.files {
				rrWrite(t, work, name, body)
			}
			rrStage(t, work)
			rrShell(t, work, c.script)
			if code, said := rrJudge(t, true); code != 0 || strings.Contains(said, "refusing") {
				t.Fatalf("code = %d, want 0; stderr:\n%s", code, said)
			}
		})
	}
}

// The trailer spellings, judged as mutsweep reads them: removalTrailers asks git
// for %(trailers:key=Refusal-Removed,valueonly,unfold) and keeps the lines of
// three parts split on ":" whose reason is not empty. Rows are taken from
// mutsweep's own tests (removed_test.go, ledgerunits_test.go) and from the review.
func TestTheTrailerSpellingsAreThoseMutsweepHonours(t *testing.T) {
	cases := []struct {
		name     string
		message  string
		honoured bool
	}{
		{"plain", "fix\n\nRefusal-Removed: g.go:Total: the caller validates\n", true},
		{"the reason holds a colon", "fix\n\nRefusal-Removed: g.go:Total: callers check: see 12\n", true},
		{"spaces around the parts", "fix\n\nRefusal-Removed:  g.go : Total :  reviewed by X \n", true},
		{"lower case key", "fix\n\nrefusal-removed: g.go:Total: why\n", true},
		{"upper case key", "fix\n\nREFUSAL-REMOVED: g.go:Total: why\n", true},
		{"a space before the colon", "fix\n\nRefusal-Removed : g.go:Total: why\n", true},
		{"a tab before the colon", "fix\n\nRefusal-Removed\t: g.go:Total: why\n", true},
		{"CRLF", "fix\r\n\r\nRefusal-Removed: g.go:Total: why\r\n", true},
		{"folded value", "fix\n\nRefusal-Removed: g.go:Total:\n  folded why\n", true},
		{"beside Co-Authored-By in one block", "fix\n\nRefusal-Removed: g.go:Total: the caller validates\nCo-Authored-By: X <x@example.invalid>\n", true},
		{"two lines, one without a reason", "fix\n\nRefusal-Removed: g.go:Total: stale\nRefusal-Removed: g.go:Other:\n", true},
		{"a trailing blank tail", "fix\n\nRefusal-Removed: g.go:Total: why" + strings.Repeat("\n", 300*1024), true},
		{"no reason", "fix\n\nRefusal-Removed: g.go:Total:\n", false},
		{"a blank reason", "fix\n\nRefusal-Removed: g.go:Total:   \n", false},
		{"no function", "fix\n\nRefusal-Removed: g.go: reason\n", false},
		{"equals instead of a colon", "fix\n\nRefusal-Removed= g.go:Total: why\n", false},
		{"a byte order mark", "fix\n\n\ufeffRefusal-Removed: g.go:Total: why\n", false},
		{"a leading space", "fix\n\n Refusal-Removed: g.go:Total: why\n", false},
		{"above the last paragraph", "fix\n\nRefusal-Removed: g.go:Total: the caller validates\n\nCo-Authored-By: X <x@example.invalid>\n", false},
		{"another key", "fix\n\nRefusal-Kept: g.go:Total: why\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			work, _ := rrRepo(t)
			rrWrite(t, work, "msg.txt", c.message)
			rrStage(t, work)
			rrGit(t, work, "commit", "-q", "--cleanup=verbatim", "-F", "msg.txt")
			want := 0
			if c.honoured {
				want = 1
			}
			if code, said := rrJudge(t, true); code != want {
				t.Fatalf("code = %d, want %d; stderr:\n%s", code, want, said)
			}
		})
	}
}

func TestRemovalAnswersReadsTheHashAndTheHonouredValues(t *testing.T) {
	got := removalAnswers("abc\ng.go:F: why\n\nnot a trailer\ng.go:F:\n\x00def\n\x00")
	if len(got) != 1 || got[0].commit != "abc" || got[0].line != "g.go:F: why" {
		t.Fatalf("got %+v", got)
	}
	if got := removalAnswers(""); len(got) != 0 {
		t.Fatalf("an empty log answered: %+v", got)
	}
}

// What the remote already holds is not published by this push, whether it came
// first, was copied by a merge of main, or is only named by a commit that reuses
// it.
func TestATrailerAlreadyOnTheRemoteIsNotCounted(t *testing.T) {
	t.Run("on main, then a clean commit on topic", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrGit(t, work, "checkout", "-q", "main")
		rrGit(t, work, "commit", "-q", "--allow-empty", "-m", "fix", "-m", rrT)
		rrGit(t, work, "push", "-q", "origin", "main")
		rrGit(t, work, "checkout", "-q", "topic")
		rrGit(t, work, "merge", "-q", "main")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "clean")
		if code, said := rrJudge(t, true); code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, said)
		}
	})
	t.Run("a merge of main brings it", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "topic work")
		rrGit(t, work, "checkout", "-q", "main")
		rrGit(t, work, "commit", "-q", "--allow-empty", "-m", "fix", "-m", rrT)
		rrGit(t, work, "push", "-q", "origin", "main")
		rrGit(t, work, "checkout", "-q", "topic")
		rrGit(t, work, "merge", "-q", "--no-ff", "-m", "merge main", "main")
		if code, said := rrJudge(t, true); code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, said)
		}
	})
	t.Run("an update of a branch the remote holds", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "fix", "-m", rrT)
		rrGit(t, work, "push", "-q", "origin", "topic")
		old := rrGit(t, work, "rev-parse", "topic")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "clean")
		t.Setenv(ghbudget.SessionEnv, "a-session")
		refs := "refs/heads/topic " + rrGit(t, work, "rev-parse", "topic") + " refs/heads/topic " + old + "\n"
		var errb bytes.Buffer
		if code := judgeRefusalRemoved([]string{"origin"}, []byte(refs), &errb); code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, errb.String())
		}
	})
	t.Run("a new commit that reuses it is refused", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrGit(t, work, "checkout", "-q", "main")
		rrGit(t, work, "commit", "-q", "--allow-empty", "-m", "fix", "-m", rrT)
		rrGit(t, work, "push", "-q", "origin", "main")
		rrGit(t, work, "checkout", "-q", "topic")
		rrStage(t, work)
		rrShell(t, work, "git commit -qC main")
		if code, said := rrJudge(t, true); code != 1 {
			t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
		}
	})
}

// A user at a terminal keeps the decision: the harness variable is the marker.
func TestAHumanPushIsNotRefused(t *testing.T) {
	work, _ := rrRepo(t)
	rrStage(t, work)
	rrGit(t, work, "commit", "-qm", "fix", "-m", rrT)
	if code, said := rrJudge(t, false); code != 0 || said != "" {
		t.Fatalf("code = %d, stderr %q; a push with no session is the user's", code, said)
	}
	if code, _ := rrJudge(t, true); code != 1 {
		t.Fatalf("the same push by an agent was not refused: code = %d", code)
	}
}

func TestDeletingARefReadsNoCommit(t *testing.T) {
	rrRepo(t)
	t.Setenv(ghbudget.SessionEnv, "a-session")
	refs := "(delete) " + strings.Repeat("0", 40) + " refs/heads/topic " + strings.Repeat("1", 40) + "\n"
	var errb bytes.Buffer
	if code := judgeRefusalRemoved([]string{"origin"}, []byte(refs), &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("code = %d, stderr %q", code, errb.String())
	}
}

// A history git cannot read is said out loud and allowed, as the other judges of
// this hook allow what they cannot judge; it is never reported as clean.
func TestAnUnreadableHistoryIsSaidAloud(t *testing.T) {
	rrRepo(t)
	t.Setenv(ghbudget.SessionEnv, "a-session")
	refs := "refs/heads/topic " + strings.Repeat("a", 40) + " refs/heads/topic " + strings.Repeat("0", 40) + "\n"
	var errb bytes.Buffer
	code := judgeRefusalRemoved([]string{"origin"}, []byte(refs), &errb)
	said := errb.String()
	if code != 0 || !strings.Contains(said, "WARNING") || !strings.Contains(said, "NOT checked") {
		t.Fatalf("code = %d, want 0 with a warning; stderr:\n%s", code, said)
	}
}

func TestAShallowCloneIsSaidAloudAndStillJudged(t *testing.T) {
	for _, withTrailer := range []bool{false, true} {
		t.Run(fmt.Sprint("trailer=", withTrailer), func(t *testing.T) {
			_, remote := rrRepo(t)
			shallow := filepath.Join(t.TempDir(), "shallow")
			rrGit(t, ".", "clone", "-q", "--depth", "1", "file://"+remote, shallow)
			t.Chdir(shallow)
			rrGit(t, shallow, "checkout", "-qb", "topic")
			rrWrite(t, shallow, "n.txt", "n\n")
			rrGit(t, shallow, "add", "-A")
			if withTrailer {
				rrGit(t, shallow, "commit", "-qm", "fix", "-m", rrT)
			} else {
				rrGit(t, shallow, "commit", "-qm", "clean")
			}
			code, said := rrJudge(t, true)
			want := 0
			if withTrailer {
				want = 1
			}
			if code != want || !strings.Contains(said, "shallow clone") {
				t.Fatalf("code = %d, want %d with the shallow warning; stderr:\n%s", code, want, said)
			}
		})
	}
}

// The judge is part of the hook: run reaches it, and an agent's push is refused
// with no variable, flag or trailer that lifts it.
func TestRunRefusesARemovalAnswerForAnAgent(t *testing.T) {
	work, _ := rrRepo(t)
	rrStage(t, work)
	rrGit(t, work, "commit", "-qm", "fix", "-m", rrT)
	tip := rrGit(t, work, "rev-parse", "topic")
	refs := "refs/heads/topic " + tip + " refs/heads/topic " + strings.Repeat("0", 40) + "\n"
	t.Setenv(ghbudget.SessionEnv, "a-session")
	for _, env := range []string{"GITSAFE_ALLOW_ATOMICWRITE", "GITSAFE_ALLOW_BIGBLOB", "MUTSWEEP_SKIP", "MODTIDY_WAIVE"} {
		t.Setenv(env, "1")
	}
	remoteTips = func(string) []string { return nil } // no network; rrRepo restores it
	var out, errb bytes.Buffer
	code := run([]string{"origin", "https://example.invalid/o/r.git"}, strings.NewReader(refs), &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "mutsweep would honour") {
		t.Fatalf("code = %d; stderr:\n%s", code, errb.String())
	}
}

func rrAgent(t *testing.T) { t.Helper(); t.Setenv(ghbudget.SessionEnv, "a-session") }

// rrTrailerCommit makes a commit on topic that carries the answer and returns its
// tip.
func rrTrailerCommit(t *testing.T, work string) string {
	t.Helper()
	rrStage(t, work)
	rrGit(t, work, "commit", "-qm", "fix", "-m", rrT)
	return rrGit(t, work, "rev-parse", "topic")
}

// Finding 1 of the review of pull request 243: a force push over a remote tip this
// repository does not hold. git log failed on the unknown old tip and the push
// was allowed, though every local commit was readable.
func TestAForcePushOverAnUnfetchedRemoteTipIsJudged(t *testing.T) {
	work, remote := rrRepo(t)
	rrStage(t, work)
	rrGit(t, work, "commit", "-qm", "clean")
	rrGit(t, work, "push", "-q", "origin", "topic")
	other := filepath.Join(t.TempDir(), "other")
	rrGit(t, ".", "clone", "-q", "-b", "topic", remote, other)
	rrWrite(t, other, "o.txt", "o\n")
	rrGit(t, other, "add", "-A")
	rrGit(t, other, "commit", "-qm", "theirs")
	rrGit(t, other, "push", "-q", "origin", "topic")
	theirs := rrGit(t, other, "rev-parse", "topic")
	tip := rrTrailerCommit(t, work)
	rrAgent(t)
	code, said := rrJudgeRefs(t, "refs/heads/topic "+tip+" refs/heads/topic "+theirs+"\n")
	if code != 1 || !strings.Contains(said, "mutsweep would honour") {
		t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
	}
	if strings.Contains(said, "NOT checked") {
		t.Fatalf("the local history was readable, yet the push is called unchecked:\n%s", said)
	}
}

// Finding 2: a source expression with a space is six fields on the line, which
// Parse dropped without a word. The line is read from the right.
func TestARefWithASpaceIsStillJudged(t *testing.T) {
	work, _ := rrRepo(t)
	tip := rrTrailerCommit(t, work)
	rrAgent(t)
	for _, local := range []string{"HEAD@{0 seconds ago}", "HEAD^{/fix it}", "a b c d"} {
		code, said := rrJudgeRefs(t, local+" "+tip+" refs/heads/y "+strings.Repeat("0", len(tip))+"\n")
		if code != 1 || !strings.Contains(said, "mutsweep would honour") {
			t.Errorf("%q: code = %d, want 1; stderr:\n%s", local, code, said)
		}
	}
}

// A line that cannot be read is never skipped in silence: it is refused, and the
// text that git would be handed as an argument is never handed to it.
func TestALineThatCannotBeReadIsNotSkipped(t *testing.T) {
	work, _ := rrRepo(t)
	tip := rrTrailerCommit(t, work)
	zero := strings.Repeat("0", len(tip))
	rrAgent(t)
	for name, line := range map[string]string{
		"three fields":         "refs/heads/topic " + tip + " refs/heads/topic",
		"not a sha":            "refs/heads/topic notasha refs/heads/topic " + zero,
		"an option as the sha": "refs/heads/topic --output=/dev/null refs/heads/topic " + zero,
		"an option as old":     "refs/heads/topic " + tip + " refs/heads/topic --upload-pack=x",
		"an empty field":       "refs/heads/topic " + tip + "  " + zero,
	} {
		code, said := rrJudgeRefs(t, line+"\n")
		if code != 1 || !strings.Contains(said, "could not be read") {
			t.Errorf("%s: code = %d, want 1 naming the unreadable line; stderr:\n%s", name, code, said)
		}
	}
}

// Ref names that start with a dash are names, never options, and a SHA-256
// repository (an all-zero id of 64 digits) is judged like any other.
func TestADashRefAndASHA256Repository(t *testing.T) {
	t.Run("ref names starting with a dash", func(t *testing.T) {
		work, _ := rrRepo(t)
		tip := rrTrailerCommit(t, work)
		rrAgent(t)
		code, said := rrJudgeRefs(t, "refs/heads/-x "+tip+" refs/heads/--force "+strings.Repeat("0", len(tip))+"\n")
		if code != 1 || !strings.Contains(said, "mutsweep would honour") {
			t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
		}
	})
	t.Run("sha256: an answer is refused, a clean commit is not", func(t *testing.T) {
		work, _ := rrRepoFormat(t, "sha256")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "clean")
		rrAgent(t)
		if code, said := rrJudge(t, true); code != 0 {
			t.Fatalf("clean: code = %d; stderr:\n%s", code, said)
		}
		rrTrailerCommit(t, work)
		code, said := rrJudge(t, true)
		if code != 1 || !strings.Contains(said, "mutsweep would honour") {
			t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
		}
		if len(rrGit(t, work, "rev-parse", "topic")) != 64 {
			t.Fatal("not a SHA-256 repository")
		}
	})
	t.Run("sha256: a deletion reads no commit", func(t *testing.T) {
		rrRepoFormat(t, "sha256")
		rrAgent(t)
		refs := "(delete) " + strings.Repeat("0", 64) + " refs/heads/topic " + strings.Repeat("1", 64) + "\n"
		if code, said := rrJudgeRefs(t, refs); code != 0 || said != "" {
			t.Fatalf("code = %d, stderr %q", code, said)
		}
	})
}

// Finding 3: a trailer that is already published is not published again, whatever
// the remote-tracking refs say.
func TestAPublishedTrailerIsNotCountedWhateverTheTrackingRefsSay(t *testing.T) {
	// publish puts a commit with the answer on main of the remote, then makes a
	// clean commit on topic over a merge of it.
	publish := func(t *testing.T) (work, remote string) {
		work, remote = rrRepo(t)
		rrGit(t, work, "checkout", "-q", "main")
		rrGit(t, work, "commit", "-q", "--allow-empty", "-m", "fix", "-m", rrT)
		rrGit(t, work, "push", "-q", "origin", "main")
		rrGit(t, work, "checkout", "-q", "topic")
		rrGit(t, work, "merge", "-q", "main")
		rrStage(t, work)
		rrGit(t, work, "commit", "-qm", "clean")
		rrAgent(t)
		return work, remote
	}
	pushed := func(t *testing.T, url string) (int, string) {
		tip := rrGit(t, ".", "rev-parse", "topic")
		var errb bytes.Buffer
		code := judgeRefusalRemoved([]string{url, url}, []byte("refs/heads/topic "+tip+" refs/heads/topic "+strings.Repeat("0", len(tip))+"\n"), &errb)
		return code, errb.String()
	}
	t.Run("a push by URL with a stale tracking ref", func(t *testing.T) {
		work, remote := publish(t)
		rrGit(t, work, "update-ref", "-d", "refs/remotes/origin/main")
		if code, said := pushed(t, remote); code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, said)
		}
	})
	t.Run("an unfetched fork that already holds main", func(t *testing.T) {
		work, remote := publish(t)
		fork := filepath.Join(t.TempDir(), "fork.git")
		rrGit(t, ".", "clone", "-q", "--bare", remote, fork)
		rrGit(t, work, "update-ref", "-d", "refs/remotes/origin/main")
		if code, said := pushed(t, fork); code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, said)
		}
	})
	t.Run("a fetched fork that is behind upstream", func(t *testing.T) {
		work, remote := publish(t)
		fork := filepath.Join(t.TempDir(), "fork.git")
		rrGit(t, ".", "init", "-q", "--bare", "-b", "main", fork)
		rrGit(t, work, "push", "-q", fork, "main~1:refs/heads/main")
		rrGit(t, work, "remote", "add", "fork", fork)
		rrGit(t, work, "fetch", "-q", "fork")
		tip := rrGit(t, ".", "rev-parse", "topic")
		var errb bytes.Buffer
		code := judgeRefusalRemoved([]string{"fork", fork}, []byte("refs/heads/topic "+tip+" refs/heads/topic "+strings.Repeat("0", len(tip))+"\n"), &errb)
		if code != 0 {
			t.Fatalf("code = %d; stderr:\n%s", code, errb.String())
		}
		_ = remote
	})
	t.Run("the remote cannot be asked: the message says it may be published", func(t *testing.T) {
		work, _ := publish(t)
		rrGit(t, work, "update-ref", "-d", "refs/remotes/origin/main")
		code, said := pushed(t, filepath.Join(t.TempDir(), "nowhere.git"))
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
		}
		for _, want := range []string{"may already be", "git fetch"} {
			if !strings.Contains(said, want) {
				t.Errorf("the message lacks %q:\n%s", want, said)
			}
		}
		for _, bad := range []string{"--amend", "rebase -i"} {
			if strings.Contains(said, bad) {
				t.Errorf("the message advises %q about a commit that may be published:\n%s", bad, said)
			}
		}
	})
	t.Run("the remote was asked and does not hold it: the commit can be reworded", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrTrailerCommit(t, work)
		rrAgent(t)
		code, said := rrJudge(t, true)
		if code != 1 || !strings.Contains(said, "git commit --amend") || strings.Contains(said, "may already be") {
			t.Fatalf("code = %d; stderr:\n%s", code, said)
		}
	})
}

// Finding 4: git settings given on the command line (-c) reach the hook through
// the environment. mutsweep reads without them, so the hook must too.
func TestTheTrailerIsReadWithoutTheCommandLineConfiguration(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"-c trailer.separators=%": {"GIT_CONFIG_PARAMETERS": "'trailer.separators'='%'"},
		"GIT_CONFIG_COUNT":        {"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "trailer.separators", "GIT_CONFIG_VALUE_0": "%"},
	} {
		t.Run(name, func(t *testing.T) {
			work, _ := rrRepo(t)
			rrTrailerCommit(t, work)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if code, said := rrJudge(t, true); code != 1 {
				t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
			}
		})
	}
	t.Run("i18n.logOutputEncoding in the repository", func(t *testing.T) {
		work, _ := rrRepo(t)
		rrTrailerCommit(t, work)
		rrGit(t, work, "config", "i18n.logOutputEncoding", "UTF-16")
		if code, said := rrJudge(t, true); code != 1 {
			t.Fatalf("code = %d, want 1; stderr:\n%s", code, said)
		}
	})
}

// The same line with a space in the local ref reached none of the hook's other
// judges either: protect.Parse skipped it, so a push to main written as
// "HEAD^{/fix it}:refs/heads/main" went past the default-branch protection. The
// hook as a whole (run) refuses it now, for a user as well as an agent.
func TestASpacedLocalRefDoesNotEscapeTheDefaultBranchProtection(t *testing.T) {
	t.Setenv(ghbudget.SessionEnv, "")
	refs := "HEAD^{/fix it} aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa refs/heads/main bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n"
	var out, errb bytes.Buffer
	if code := run([]string{"origin", "https://github.com/x/y.git"}, strings.NewReader(refs), &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1; stderr:\n%s", code, errb.String())
	}
}
