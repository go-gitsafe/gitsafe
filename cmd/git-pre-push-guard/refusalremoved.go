package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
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
// publish: those reachable from the pushed tip and not under the old tip of the
// ref when this repository has that tip (a force push over a tip it never
// fetched leaves it out and judges the rest). Remote-tracking refs are NOT
// evidence of publication: the pusher can create them (git update-ref, a clone
// of a clone, git fetch of a sibling) and they go stale.
//
// Only when that range holds a candidate, the pushed-to URL itself is asked what
// it holds (git ls-remote, bounded, no prompt: askRemote), and what it
// advertises and this repository holds is left out; a trailer already on the
// remote, including one that arrives through a merge of main, is not counted.
// The ordinary clean push has no candidate and makes no network call. What
// remains is refused. The advice to reword (amend, rebase) is given only when
// the remote was read in full and every tip it advertises is held here, so none
// can contain the commit; otherwise (a tip not held, or the remote cannot be
// asked) the refusal says the commit may already be published, to fetch first,
// and gives no advice to rewrite it.
//
// The trailer is read by git itself, with the very format string mutsweep uses,
// in an environment without the command-line configuration (-c,
// GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT) that mutsweep drops, and with the
// encoding fixed, then judged by mutsweep's own rule (the value is
// "<file>:<func>: <reason>", the reason is not empty), so the two cannot
// disagree about what a spelling means (case, a tab or a space before the
// colon, CRLF, a folded value).
//
// A line of the ref list that cannot be read is refused, never skipped: this
// judge would otherwise pass a push it never looked at.
//
// Who is an agent: ghbudget.SessionEnv, CLAUDE_CODE_SESSION_ID, which the harness
// sets for every command an agent runs and which a hook inherits; a user typing
// in a terminal has none, and keeps the decision. No variable, flag or trailer
// lifts this. An agent's push goes through only by the reviewed route
// (refusalremoved_reviewed.go): every commit that carries the trailer has two
// distinct reviews, on the open pull request of the pushed branch, that name its
// full SHA and quote the trailer. Anything that cannot be read refuses.
//
// A history git cannot read (a broken ref, an object missing from what this
// judge must walk) is refused, naming what could not be read: a push this judge
// could not look at is not passed. A shallow clone is said on stderr and goes on.
// An old remote tip this repository does not hold is left out, not an error.
func judgeRefusalRemoved(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv(ghbudget.SessionEnv) == "" {
		return 0
	}
	remote, url := "origin", ""
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	if len(args) >= 2 {
		url = args[1]
	}
	ups, ok := protect.ParseAll(bytes.NewReader(refs))
	for _, u := range ups {
		// An object name only: it ends up in git's argument list.
		if !objectID.MatchString(u.LocalSHA) || !objectID.MatchString(u.RemoteSHA) {
			ok = false
		}
	}
	if !ok {
		fmt.Fprintf(stderr, "\ngit: refusing to push — the list of refs git gave the hook could not be read,\n  so the push cannot be checked for a %s trailer. This is a defect to report to go-gitsafe/gitsafe, not a push to retry another way.\n\n", removalTrailerKey)
		return 1
	}
	type pending struct {
		u       protect.Update
		exclude []string
		found   []removalAnswer
	}
	var work []pending
	for _, u := range ups {
		if u.Deleting() {
			continue
		}
		var exclude []string
		// The old tip is left out only when this repository has it: a force push
		// over a tip that was never fetched must not make the log fail.
		if !u.Creating() {
			if _, err := gitOutput("--no-replace-objects", "cat-file", "-e", u.RemoteSHA+"^{commit}"); err == nil {
				exclude = append(exclude, u.RemoteSHA)
			}
		}
		out, err := removalLog(u.LocalSHA, exclude)
		if err != nil {
			return refuseUnreadable(stderr, u.LocalRef, err)
		}
		if shallow, _ := gitOutput("rev-parse", "--is-shallow-repository"); shallow == "true" {
			fmt.Fprintf(stderr, "\ngit-pre-push-guard: WARNING: this is a shallow clone: the history of %s may be cut, so a %s trailer may be out of sight.\n\n", u.LocalRef, removalTrailerKey)
		}
		work = append(work, pending{u: u, exclude: exclude, found: removalAnswers(out)})
	}
	// Only now, with a candidate in hand, is the remote asked. What it advertises
	// and this repository holds is left out; nothing else is evidence that a
	// commit is published (a remote-tracking ref can be made by the pusher, and
	// goes stale). The ordinary clean push has no candidate and costs no call.
	var answer *remoteAnswer
	asked := false
	for i := range work {
		if len(work[i].found) == 0 {
			continue
		}
		if !asked {
			asked = true
			if url != "" {
				answer = askRemote(url)
			}
		}
		if answer == nil || len(answer.held) == 0 {
			continue
		}
		out, err := removalLog(work[i].u.LocalSHA, append(append([]string{}, work[i].exclude...), answer.held...))
		if err != nil {
			return refuseUnreadable(stderr, work[i].u.LocalRef, err)
		}
		work[i].found = removalAnswers(out)
	}
	// Settled: the remote was read in full and every tip it advertises is held
	// here, so none contains the commits found and they can still be reworded.
	// One tip not held may contain them.
	settled := answer.allHeld()
	var found []removalAnswer
	var pushes []reviewedPush
	for _, w := range work {
		found = append(found, w.found...)
		if len(w.found) > 0 {
			pushes = append(pushes, reviewedPush{remoteRef: w.u.RemoteRef, found: w.found})
		}
	}
	if len(found) == 0 {
		return 0
	}
	unreviewed := reviewedRemovals(url, pushes, stderr)
	if unreviewed == nil {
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
	fmt.Fprintf(stderr, "\n  The one other route is review. It was not met:\n      %v\n", unreviewed)
	fmt.Fprintf(stderr, "  It needs exactly one open pull request of this repository whose head is the\n")
	fmt.Fprintf(stderr, "  pushed branch, and on it comments or reviews by %d DISTINCT reviewer ids,\n", minReviewers)
	fmt.Fprintf(stderr, "  posted after the commit date by an owner, member or collaborator, each with:\n")
	fmt.Fprintf(stderr, "      Reviewer-agent: <id> (<model>)\n")
	fmt.Fprintf(stderr, "      the full 40-character SHA of the commit\n")
	fmt.Fprintf(stderr, "      Verdict: MERGE | MERGE-OK | SOUND | APPROVE\n")
	fmt.Fprintf(stderr, "      Reviewed-by: <N> agent(s), <model(s)>\n")
	fmt.Fprintf(stderr, "      every %s value of the commit, quoted verbatim\n", removalTrailerKey)
	fmt.Fprintf(stderr, "  and no objection posted since the commit date.\n\n")
	if settled {
		fmt.Fprintf(stderr, "  The remote does not hold these commits, so their messages can still be reworded:\n")
		fmt.Fprintf(stderr, "      git commit --amend   (the last commit), or git rebase -i <base> (older ones)\n\n")
	} else {
		fmt.Fprintf(stderr, "  These commits may already be published: the remote could not be asked\n")
		fmt.Fprintf(stderr, "  what it holds, and this repository may not have fetched it. Run\n")
		fmt.Fprintf(stderr, "      git fetch %s\n", remote)
		fmt.Fprintf(stderr, "  and push again. Do not rewrite history that may be published.\n\n")
	}
	return 1
}

// refuseUnreadable refuses a push whose history this judge had to read and git
// could not: a push it could not look at is not a push it may let through.
func refuseUnreadable(stderr io.Writer, ref string, err error) int {
	fmt.Fprintf(stderr, "\ngit: refusing to push — git could not read the commits of %s (%v),\n  so they cannot be checked for a %s trailer. Repair the repository (a missing object: git fetch, or git fsck) and push again.\n\n", ref, err, removalTrailerKey)
	return 1
}

// removalLog reads the commits reachable from tip and not under the commits in
// exclude. It does not use remote-tracking refs: they are not evidence. It runs without the command-line git
// configuration and with a fixed encoding, so that what it reads is what
// mutsweep reads later.
func removalLog(tip string, exclude []string) (string, error) {
	argv := append([]string{
		"--no-replace-objects", "log", "-z", "--no-show-signature", "--encoding=UTF-8",
		"--format=%H%n%(trailers:key=" + removalTrailerKey + ",valueonly,unfold)",
		tip, "--not",
	}, exclude...)
	cmd := exec.Command("git", argv...)
	cmd.Env = withoutCommandLineConfig(os.Environ())
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// withoutCommandLineConfig drops the variables through which git -c and
// GIT_CONFIG_COUNT hand settings to a child: mutsweep reads without them.
func withoutCommandLineConfig(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GIT_CONFIG_PARAMETERS" || k == "GIT_CONFIG_COUNT" ||
			strings.HasPrefix(k, "GIT_CONFIG_KEY_") || strings.HasPrefix(k, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, kv)
	}
	return out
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
