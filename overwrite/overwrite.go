// Package overwrite recognises a command that writes an old version of a file
// over work git does not have: `git show main:f.go > f.go` while f.go holds
// changes that are neither staged nor committed.
//
// That line is `git checkout main -- f.go` spelled with a redirection. Package
// discard refuses the checkout whatever the state of the file, because its text
// is enough. Here the text is not enough: the same redirection onto a clean file
// or a scratch copy loses nothing. So this rule asks git about the target, and
// only about a target that the output of `git show` or `git cat-file` reaches.
//
// It came from a loss: a proof that a test failed on main put main's version of
// a file in place with `git show`, over an hour of uncommitted work, in the same
// batch as the copy that was meant to save it.
//
// What it does not judge, so that nobody reads its silence as an answer:
//   - a program that writes its own output (`go run ./gen > table.go`): running
//     it again over its last output is the normal way to work;
//   - `cp` and `mv`, which are also how work is restored from a copy;
//   - `>>`, which keeps what is there;
//   - a file git does not track;
//   - a target spelled with a variable other than $HOME and $PWD, or relative to
//     a directory that `cd` took from one; a glob or a brace pattern is taken
//     for the name of a file; a directory changed by `pushd`, `builtin cd` or a
//     `cd "$(…)"` is not followed;
//   - what is inside backticks or inside a ${…}, the body of `function f { … }`,
//     and a command behind the options of `time`;
//   - a target inside a process substitution (`> >(cat > f)`), or the output of a
//     here-document whose body runs `git show`, or a quoted target after an
//     unquoted here-document that holds a `$(`;
//   - a file marked skip-worktree or assume-unchanged, which git does not
//     compare, and a name whose case differs from the one git tracks;
//   - a version that goes through a variable (`x=$(git show …); echo "$x" > f`)
//     or a here-string (`cat <<< "$(git show …)" > f`);
//   - a script run by another shell (`sh -c '…'`), a `tee` started by another
//     program (`sudo tee f`), and a text over [MaxCommand] bytes.
//
// It can also refuse what loses nothing. The body of an unquoted here-document
// that holds a `$(` is read as commands, so a line of prose there that spells
// the command is judged. Inside [[ ]], what follows a && or a || is too.
//
// Asking git is not free of effects: `git status` runs the clean filter that the
// repository of the target configures for it, as any `git status` there does.
package overwrite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/discard"
)

const (
	// MaxCommand is the longest command read, in bytes.
	MaxCommand = 64 << 10
	// MaxTime bounds what one command may spend asking git.
	MaxTime = 5 * time.Second
)

// Advice says what to do instead.
const Advice = "Commit the work first, in a command of its own, then run this again; or do it in\n" +
	"another worktree. A copy made on the same line is not yet a copy anyone has checked.\n" +
	"If the changes really are to be thrown away: " + discard.Escape + "=1 git show …"

// Finding is one refusal, or the zero value.
type Finding struct {
	Match string // the statement that writes
	Why   string
}

// Found reports whether there is something to refuse.
func (f Finding) Found() bool { return f.Why != "" }

// Check reports whether cmd, run in cwd, writes the output of `git show` or
// `git cat-file` over a tracked file with changes that are not staged. home is
// $HOME.
func Check(cmd, cwd, home string) Finding {
	if !mayInvolve(cmd) {
		return Finding{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), MaxTime)
	defer cancel()
	return check(cmd, cwd, home, func(path string) (bool, error) { return unsaved(ctx, path) })
}

// mayInvolve keeps the scan and git out of nearly every command.
func mayInvolve(cmd string) bool {
	return len(cmd) <= MaxCommand &&
		strings.Contains(cmd, "git") &&
		(strings.Contains(cmd, "show") || strings.Contains(cmd, "cat-file")) &&
		(strings.Contains(cmd, ">") || strings.Contains(cmd, "tee"))
}

// unsaved reports whether path is a file git tracks whose content differs from
// the index: what is staged can be read back, what is not is only in the file.
func unsaved(ctx context.Context, path string) (bool, error) {
	// a redirection writes through a symbolic link, so git is asked about the
	// file at its end.
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // nothing there to lose
	}
	if err != nil {
		return false, err
	}
	if info, err := os.Stat(real); err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	c := exec.CommandContext(ctx, "git", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false",
		"-C", filepath.Dir(real), "status", "--porcelain=v1", "-z", "--ignore-submodules", "--", filepath.Base(real))
	c.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	// a clean filter started by git keeps stderr open after git is killed.
	c.WaitDelay = time.Second
	// the type is written out for mutsweep: it reads no import, and does not follow
	// a call, here to unreadable, when it knows the type of none of the arguments.
	var ran error = c.Run()
	if err := unreadable(ran, strings.TrimSpace(stderr.String()), real); err != nil {
		return false, err
	}
	if err := ran; err != nil {
		said := strings.TrimSpace(stderr.String())
		if strings.Contains(said, "not a git repository") || strings.Contains(said, "must be run in a work tree") {
			return false, nil
		}
		return false, fmt.Errorf("git status: %w: %s", err, said)
	}
	// "XY name": Y compares the file with the index. A blank is no difference, and
	// ? and ! are files git does not track.
	out := stdout.String()
	return len(out) > 1 && !strings.ContainsRune(" ?!", rune(out[1])), nil
}

// unreadable is the error of a git status that ended with ran and said this about
// the file real, when it is in a repository git cannot read. git says the same
// words outside any repository and in front of one it cannot read, such as a
// worktree whose entry was pruned.
func unreadable(ran error, said, real string) error {
	if ran == nil {
		return nil // a clean filter may say anything
	}
	if strings.Contains(said, "not a git repository: ") ||
		strings.Contains(said, "not a git repository") && belowDotGit(real) {
		return fmt.Errorf("git status cannot read the repository: %s", said)
	}
	return nil
}

// belowDotGit reports whether a directory above path holds a .git, whatever its
// state.
func belowDotGit(path string) bool {
	for dir, up := path, filepath.Dir(path); up != dir; dir, up = up, filepath.Dir(up) {
		if _, err := os.Lstat(filepath.Join(up, ".git")); err == nil {
			return true
		}
	}
	return false
}
