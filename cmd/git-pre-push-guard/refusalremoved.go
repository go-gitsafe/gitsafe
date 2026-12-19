package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/go-gitsafe/gitsafe/ghbudget"
	"github.com/go-gitsafe/gitsafe/protect"
)

// removalTrailerKey is the trailer mutsweep (go-fleettools/mutate,
// mutsweep/removed.go, removalTrailers) reads as the answer to a removed refusal.
const removalTrailerKey = "Refusal-Removed"

// judgeRefusalRemoved refuses, for an agent, a push that would publish a commit
// whose own message carries a Refusal-Removed trailer that mutsweep would honour.
//
// The evidence is the commit, not the shell text that made it: whatever spelling
// wrote the message (-m, -F, a heredoc, an editor, a rebase, a merge, a script),
// the pre-push hook reads the real message of each commit the push would
// publish, those reachable from the pushed tip and on no remote ref. A trailer
// already on the remote, including one that arrives through a merge of main, is
// not counted: it is not published by this push.
//
// The trailer is read by git itself, with the very format string mutsweep uses,
// then judged by mutsweep's own rule (the value is "<file>:<func>: <reason>", the
// reason is not empty), so the two cannot disagree about what a spelling means
// (case, a tab or a space before the colon, CRLF, a folded value).
//
// Who is an agent: ghbudget.SessionEnv, CLAUDE_CODE_SESSION_ID, which the harness
// sets for every command an agent runs and which a hook inherits; a user typing
// in a terminal has none, and keeps the decision. There is no escape, no waiver
// and no trailer that lifts this: the way out is in the message printed below.
//
// A history git cannot read is said out loud on stderr and allowed, as the other
// judges of this hook allow what they cannot judge, and never reported as clean.
func judgeRefusalRemoved(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv(ghbudget.SessionEnv) == "" {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	var found []removalAnswer
	for _, u := range protect.Parse(bytes.NewReader(refs)) {
		if u.Deleting() {
			continue
		}
		revArgs := []string{u.LocalSHA, "--not", "--remotes=" + remote}
		if !u.Creating() {
			revArgs = append(revArgs, u.RemoteSHA)
		}
		out, err := gitOutput(append([]string{
			"--no-replace-objects", "log", "-z", "--no-show-signature",
			"--format=%H%n%(trailers:key=" + removalTrailerKey + ",valueonly,unfold)",
		}, revArgs...)...)
		if err != nil {
			fmt.Fprintf(stderr, "\ngit-pre-push-guard: WARNING: could not read the commits of %s to look for a %s trailer (%v).\n  This push is NOT checked for it.\n\n", u.LocalRef, removalTrailerKey, err)
			continue
		}
		if shallow, _ := gitOutput("rev-parse", "--is-shallow-repository"); shallow == "true" {
			fmt.Fprintf(stderr, "\ngit-pre-push-guard: WARNING: this is a shallow clone: the history of %s may be cut, so a %s trailer may be out of sight.\n\n", u.LocalRef, removalTrailerKey)
		}
		found = append(found, removalAnswers(out)...)
	}
	if len(found) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — it would publish %d %s trailer(s) that mutsweep would honour:\n\n", len(found), removalTrailerKey)
	for _, a := range found {
		fmt.Fprintf(stderr, "      %s  %s: %s\n", a.commit, removalTrailerKey, a.line)
	}
	fmt.Fprintf(stderr, "\n  A refusal that was removed is not answered by a sentence in a commit\n")
	fmt.Fprintf(stderr, "  message: the guard stays. Either:\n")
	fmt.Fprintf(stderr, "    - restore the refusal (put the guard back), or\n")
	fmt.Fprintf(stderr, "    - add the new refusal beside the old one, so the case is still refused.\n")
	fmt.Fprintf(stderr, "  If mutsweep misreads a refusal that is kept, that is a defect in\n")
	fmt.Fprintf(stderr, "  go-fleettools/mutate (see mutate#90): report it there.\n")
	fmt.Fprintf(stderr, "  The commit is not pushed yet, so its message can still be reworded:\n")
	fmt.Fprintf(stderr, "      git commit --amend   (the last commit), or git rebase -i <base> (older ones)\n\n")
	return 1
}

// removalAnswer is one honoured trailer: the commit that carries it and the value.
type removalAnswer struct{ commit, line string }

// removalAnswers reads the output of
// `git log -z --format=%H%n%(trailers:key=Refusal-Removed,valueonly,unfold)`: per
// commit, its hash then the trailer values, one per line. A value is honoured as
// mutsweep's removalTrailers honours it: "<file>:<func>: <reason>", three parts
// split on ":", with a reason that is not empty.
func removalAnswers(logOut string) []removalAnswer {
	var found []removalAnswer
	for _, rec := range strings.Split(logOut, "\x00") {
		hash, values, _ := strings.Cut(strings.TrimLeft(rec, "\n"), "\n")
		for _, line := range strings.Split(values, "\n") {
			parts := strings.SplitN(line, ":", 3)
			if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
				continue
			}
			found = append(found, removalAnswer{commit: strings.TrimSpace(hash), line: strings.TrimSpace(line)})
		}
	}
	return found
}
