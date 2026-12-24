// Command ghrelease merges a pull request and tags what it merged, as ONE
// operation.
//
// # Why this exists
//
// Merging and tagging were two commands, and three times in one day the tag
// landed on a commit that did not contain the merge. Every time the shape was
// the same:
//
//	ghmerge 21 | tail -2 && git tag v0.12.0 origin/main && gitpush origin v0.12.0
//
// ghmerge refuses correctly and exits non-zero. The PIPE throws that away: a
// pipeline's status is the status of its last command, and tail always
// succeeds. So the refusal printed, the chain continued, and a version tag was
// published pointing at a main that did not have the fix in it. A published tag
// cannot be moved -- the module proxy has it -- so each mistake cost a version
// number, permanently.
//
// A rule against this did not work; it was written down and broken three times.
// So the two steps become one command with one exit status and nothing between
// them to drop it.
//
// # What it refuses
//
// It tags the pull request's MERGE COMMIT, by its hash, not a branch name.
// Tagging a branch is what went wrong: "origin/main" was a perfectly good green
// commit that simply was not the one intended. A merge commit cannot be the
// wrong one, because it is the thing that was just merged.
//
// It refuses a tag that already exists, rather than moving it. It refuses to
// run at all if the merge did not happen, whatever the reason -- red checks, no
// checks, a conflict -- because it runs ghmerge and takes its exit status
// seriously, which is the whole point.
//
// # The fourth occurrence, in a new spelling
//
// On 2026-10-10 the same mistake happened a fourth time, and not through a pipe:
//
//	ghmerge go-gitsafe/gitsafe 40                      # merged, 8/8 green
//	SHA=$(gh api repos/.../commits/main --jq .sha)     # read a MOVING ref
//	gh api -X POST .../git/refs -f sha="$SHA"
//
// A peer merged another pull request between the verification and the tag, so
// v0.6.1 landed on a commit whose checks were still running. It happened to be
// green. "Tagging a branch" above is the same error; `commits/main` is just
// another name for it.
//
// What sent someone around this command was the DRY RUN's wording. It said
// "would merge X, then tag its merge commit TAG" whatever the state, which reads
// as "will try to merge" for a pull request that is already merged -- and
// ghmerge exits 0 on one of those, so this command would have tagged the right
// commit. So the dry run now NAMES the commit it would tag. A person can then
// compare it to the sha whose checks they watched, which is the step that was
// missing.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/cliflags"
	"github.com/go-gitsafe/gitsafe/darwingate"
	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/go-gitsafe/gitsafe/ghbudget"
	"github.com/go-gitsafe/gitsafe/relver"
	"github.com/go-gitsafe/gitsafe/reviewgate"
	"github.com/go-gitsafe/gitsafe/sumdb"
	"github.com/go-gitsafe/gitsafe/waiver"
	"github.com/spf13/cobra"
)

const (
	apiBase      = "https://api.github.com"
	defaultToken = ".github-token"
)

// Seams, so the tests drive a merge that refuses, a tag that exists and a
// GitHub that says no, without a network or a repository.
var (
	osExit      = os.Exit
	userHomeDir = os.UserHomeDir
	runMerge    = execMerge
	// ghmergeHelp is `ghmerge --help`, asked once when a waiver is requested.
	ghmergeHelp = func() (string, error) {
		out, err := exec.Command("ghmerge", "--help").CombinedOutput()
		return string(out), err
	}
	// Every GitHub answer ghrelease receives is also one line of the fleet's
	// budget ledger (fingerprint, route, counter: never the token); a ledger
	// that cannot be written changes nothing here.
	httpDo = func(req *http.Request) (*http.Response, error) {
		return (&http.Client{Timeout: 30 * time.Second, Transport: ghbudget.Recorder(nil, ghbudget.DefaultLedgerPath())}).Do(req)
	}
)

func main() { osExit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// run builds the command and drives it through the adapter, so the tests reach
// the argument handling a person gets, single-dash spellings included.
func run(args []string, stdout, stderr io.Writer) int {
	cmd := RootCmd()
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	return cliflags.Run(cmd, args)
}

type options struct {
	tokenFile, notesFile string
	dry, releaseOnly     bool
	noBackfill           bool
	backfillMax          int
	waitMain             time.Duration
	noMainCI             bool
	allowLower           bool
	// makeLatest: a nested module's release is NOT marked Latest unless this is
	// set (the repository's Latest stays the root module's); see nested.go.
	makeLatest bool
	// waive, evidence, mainEvidence: see package waiver and waive.go. A check
	// that never started may be waived on a local run recorded as a comment on
	// the pull request; the default-branch wait needs its own evidence, naming
	// the merge commit.
	waive                  []string
	evidence, mainEvidence string
	// issuesWaiver is passed to ghmerge's issues gate (see package issuegate).
	issuesWaiver    string
	issuesWaiverSet bool
	// commitMessage is passed to ghmerge: the squash commit's message, which
	// replaces the commits' messages in the closing-keywords check.
	commitMessage    string
	commitMessageSet bool
	// review and noReview: the REVIEW GATE (package reviewgate), passed to ghmerge
	// and, for a pull request that is already merged, applied here. One of the two
	// is required unless -dry-run, which merges and tags nothing.
	review, noReview       string
	reviewSet, noReviewSet bool
	// waitSumdb and noSumdb: after the release, wait for the checksum database to
	// know the tag (sumdbwait.go). noSumdb opts out, with a stamped reason.
	waitSumdb  time.Duration
	noSumdb    string
	noSumdbSet bool
	// replaceTarget: a nested module whose go.mod declares a path that does not end
	// in /<dir> is accepted (nested.go).
	replaceTarget bool
}

// errMergedIssuesOpen is ghmerge's exit status 3: the pull request WAS merged,
// but an issue it closes could not be closed. The tag is still cut, because
// the merge commit exists and a release is not undone by an open issue; the
// run then exits non-zero so the issue is not forgotten.
var errMergedIssuesOpen = errors.New("merged, but an issue the pull request closes could not be closed")

// RootCmd returns the command, for tests to drive with SetArgs/SetOut/SetErr.
// backfill is a real subcommand, so `ghrelease backfill -h` is asked of it.
func RootCmd() *cobra.Command {
	var o options
	c := &cobra.Command{
		Use:   "ghrelease [flags] [owner/repo] <pr-number> <tag>",
		Short: "Merge a pull request, tag its merge commit and publish the release",
		Long: "Merge a pull request, tag its merge commit and publish the release.\n\n" +
			darwingate.Help,
		// A positional that is not a verb is the repository, the number or the
		// tag; it must reach RunE rather than be refused as an unknown command.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.issuesWaiverSet = cmd.Flags().Changed("issues-waiver")
			o.commitMessageSet = cmd.Flags().Changed("commit-message")
			o.reviewSet = cmd.Flags().Changed("review")
			o.noReviewSet = cmd.Flags().Changed("no-review")
			o.noSumdbSet = cmd.Flags().Changed("no-sumdb")
			if code := execute(args, o, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return cliflags.Status(code)
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&o.tokenFile, "token-file", "", "the file holding the token (default ~/"+defaultToken+")")
	f.BoolVar(&o.dry, "dry-run", false, "say what would happen, merge nothing and tag nothing")
	f.StringVar(&o.notesFile, "notes-file", "", "the release notes (default: GitHub's, generated from the pull requests merged since the previous tag)")
	f.BoolVar(&o.releaseOnly, "release-only", false, "create the GitHub release of an EXISTING tag, and nothing else: "+
		"[owner/repo] <tag> (the resume after \"tag created, release missing\")")
	f.BoolVar(&o.noBackfill, "no-backfill", false, "do not create the missing releases of the repository's older tags")
	f.IntVar(&o.backfillMax, "backfill-max", defaultBackfillMax, "at most this many older tags released per run (oldest first)")
	f.DurationVar(&o.waitMain, "wait-main", defaultWaitMain, "after the merge, wait up to this long for every workflow run on the default branch at the merge commit "+
		"to complete, and tag only if all succeeded (skipped and neutral are not failures); 0 disables the wait, loudly. "+
		"A job NO RUNNER ACQUIRED (cancelled, zero steps, no runner) is reported as NOT ACQUIRED, not as a failure: the failed jobs are re-run ONCE and judged again; a second one refuses. "+
		"Before a FRESH merge the REST budget (GET /rate_limit, free) must cover margin + merge + this wait's polls + tag/release + what the rest of the fleet spends meanwhile, or nothing is merged")
	f.BoolVar(&o.noMainCI, "no-main-ci", false, "tag even when NO workflow run appears on the default branch within 2 minutes (a repository without CI on push to main)")
	f.BoolVar(&o.allowLower, "allow-lower", false, "tag even when the tag is not above the repository's highest release (a deliberate backport on a release branch); "+
		"the release is then NOT marked Latest (make_latest false), so a backport never becomes @latest")
	f.BoolVar(&o.makeLatest, "make-latest", false, "for a nested module's tag (<dir>/vX.Y.Z): let GitHub mark the release Latest "+
		"(default: it is not, the repository's Latest stays the root module's)")
	f.StringArrayVar(&o.waive, "waive", nil, "waive this check, which must have NEVER STARTED (no runner acquired, no step run); repeatable; "+
		"passed to ghmerge and applied again to the merge commit; needs --evidence")
	f.StringVar(&o.evidence, "evidence", "", "URL of the pull request comment, written by you, holding the full SHA of the pull request's head: "+
		"the record of the local run standing in for the waived check (required with --waive)")
	f.StringVar(&o.mainEvidence, "main-evidence", "", "the same for the MERGE COMMIT: a comment on the pull request holding the merge commit's full SHA. "+
		"Without it a waived check that also failed to start on the default branch merges but is not tagged")
	f.StringVar(&o.issuesWaiver, "issues-waiver", "", "passed to ghmerge: merge although the body mentions an open issue without Closes/Fixes/Resolves or Refs in front of it; "+
		"the reason is recorded as a comment on the pull request; an empty reason is refused")
	f.StringVar(&o.commitMessage, "commit-message", "", "passed to ghmerge: the squash commit's message body. The closing-keywords check then judges the pull request's body and THIS text "+
		"instead of the commits' messages, so a commit that says Closes #N against a body that says Refs #N is settled without a force push")
	f.StringVar(&o.review, "review", "", "the REVIEW GATE: the URL of a review or comment on THIS pull request (https://github.com/o/r/pull/N#pullrequestreview-ID, "+
		"#issuecomment-ID or #discussion_rID) that holds the pull request's full 40-character head SHA, read from the API, and a line "+
		"`Verdict: MERGE|MERGE-OK|SOUND|APPROVE` (DEFECT or BLOCK refuse; prose is never read), by someone other than the head commit's author; the same account with a line "+
		"\"Reviewed-by: <N> agent(s), <model(s)>\" is stamped WITHOUT independent review (AI reviewers post under the author's own account: that line is an ATTESTATION, not proof of identity; with 2 to 10 linked per-agent verdict comments see ghmerge --help: stamped as reviewed by N agents). "+
		"Passed to ghmerge; for a pull request already merged it is checked here before the tag. An unreadable review is UNREAD: exit status 5, never a pass. "+
		"One of --review and --no-review is required (except with --dry-run): the default is to refuse")
	f.StringVar(&o.noReview, "no-review", "", "the REVIEW GATE, waived: tag although no review is cited; the reason is stamped in the release notes "+
		"and as a comment on the pull request; an empty reason is refused; opposite of --review")
	f.DurationVar(&o.waitSumdb, "wait-sumdb", defaultWaitSumdb, "after the release, wait up to this long for sum.golang.org to know the new tag, asking as a consumer does "+
		"(the real go command, package sumdb); must be above 0. Not verified in time or unreadable: the release stands, the run prints "+
		"\"released, NOT yet verified on sumdb\" and exits 6 (7 if the database and the proxy disagree); an environment that opts out (GOPRIVATE/GONOSUMDB match, GOSUMDB=off or another database) is stamped in the release notes and exits 6, never 0 (--no-sumdb <reason> opts out on purpose). "+
		"Not done with --release-only")
	f.StringVar(&o.noSumdb, "no-sumdb", "", "do not wait for the checksum database; the reason is required (an empty one is refused) and is stamped in the release notes")
	f.BoolVar(&o.replaceTarget, "replace-target", false, "for a nested module's tag (<dir>/vX.Y.Z): accept a <dir>/go.mod that declares a module path NOT ending in /<dir> "+
		"(a module consumed only through `replace <declared path> => <repo>/<dir> vX`); the sumdb wait still asks for <repo>/<dir>, where the zip is served, "+
		"and the release notes say so. Refused on a tag whose declared path does end in /<dir>, and on a root tag")
	c.AddCommand(backfillCmd())
	return c
}

func execute(args []string, o options, stdout, stderr io.Writer) int {
	tokenFile, dry, notesFile, releaseOnly, noBackfill, backfillMax :=
		&o.tokenFile, &o.dry, &o.notesFile, &o.releaseOnly, &o.noBackfill, &o.backfillMax
	var notes *string
	if *notesFile != "" {
		b, err := os.ReadFile(*notesFile)
		if err != nil {
			fmt.Fprintf(stderr, "ghrelease: cannot read the notes file: %v\n", err)
			return 2
		}
		s := string(b)
		notes = &s
	}
	if *releaseOnly {
		code := resumeRelease(args, *tokenFile, notes, o.makeLatest, stdout, stderr)
		fmt.Fprintf(stdout, "--release-only: the wait for the checksum database was skipped; nothing says the tag is verified on sumdb\n")
		return code
	}
	if o.waitMain < 0 {
		fmt.Fprintf(stderr, "ghrelease: -wait-main %s: want a duration of 0 or more\n", o.waitMain)
		return 2
	}
	repo, number, tag, err := target(args)
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		fmt.Fprintf(stderr, "usage: ghrelease [flags] [owner/repo] <pr-number> <tag>\n")
		return 2
	}
	sumdbStamp, inheritedWhy := "", ""
	if o.noSumdbSet {
		why, err := sumdb.Waiver("--no-sumdb", o.noSumdb)
		if err != nil {
			fmt.Fprintf(stderr, "ghrelease: %v\n", err)
			return 2
		}
		sumdbStamp, _ = sumdb.Stamp("Released", "--no-sumdb", why)
	} else if o.waitSumdb <= 0 || o.waitSumdb > sumdb.MaxDeadline {
		// Refused before anything is merged or tagged: sumdb.Wait would refuse it
		// too, but as UNREAD, after the release.
		fmt.Fprintf(stderr, "ghrelease: --wait-sumdb %s: want a duration in (0, %s] (to not wait, give --no-sumdb <reason>)\n", o.waitSumdb, sumdb.MaxDeadline)
		return 2
	} else if why := inheritedOptOut(repo, tag); why != "" {
		// An opt-out nobody typed (GOSUMDB=off, a GOPRIVATE match, another
		// database): stamped like --no-sumdb, and never exit 0 as verified.
		inheritedWhy = why
		sumdbStamp, _ = sumdb.Stamp("Released", "inherited environment, not --no-sumdb", why)
	}
	dir, _, _ := relver.SplitTag(tag) // "" for the root module; target has checked the shape
	if o.replaceTarget && dir == "" {
		fmt.Fprintf(stderr, "ghrelease: --replace-target is for a nested module's tag (<dir>/vX.Y.Z); %s is the root module's\n", tag)
		return 2
	}
	if o.issuesWaiverSet {
		if strings.TrimSpace(o.issuesWaiver) == "" {
			fmt.Fprintf(stderr, "ghrelease: --issues-waiver needs a reason; there is no default and an empty one is refused\n")
			return 2
		}
		// Before any network call, like --waive: an older ghmerge has no such flag.
		if out, err := ghmergeHelp(); err != nil || !strings.Contains(out, "--issues-waiver") {
			fmt.Fprintf(stderr, "ghrelease: the ghmerge on PATH has no issues gate (--issues-waiver), so nothing was asked of GitHub.\n"+
				"ghrelease: install a current one: GOBIN=~/.local/bin go install github.com/go-gitsafe/gitsafe/cmd/ghmerge@latest\n")
			return 1
		}
	}
	if o.commitMessageSet {
		if strings.TrimSpace(o.commitMessage) == "" {
			fmt.Fprintf(stderr, "ghrelease: --commit-message needs a message; an empty one is refused\n")
			return 2
		}
		if out, err := ghmergeHelp(); err != nil || !strings.Contains(out, "--commit-message") {
			fmt.Fprintf(stderr, "ghrelease: the ghmerge on PATH has no --commit-message, so nothing was asked of GitHub.\n"+
				"ghrelease: install a current one: GOBIN=~/.local/bin go install github.com/go-gitsafe/gitsafe/cmd/ghmerge@latest\n")
			return 1
		}
	}
	stamp := ""
	switch {
	case o.reviewSet && o.noReviewSet:
		fmt.Fprintf(stderr, "ghrelease: --review and --no-review are opposites; give one\n")
		return 2
	case o.reviewSet && strings.TrimSpace(o.review) == "":
		fmt.Fprintf(stderr, "ghrelease: --review needs the URL of a review; there is no default and an empty one is refused\n")
		return 2
	case o.noReviewSet:
		why, err := reviewgate.Waiver(o.noReview)
		if err != nil {
			fmt.Fprintf(stderr, "ghrelease: %v\n", err)
			return 2
		}
		o.noReview = why
		stamp = reviewgate.Stamp("Tagged", why) + fmt.Sprintf(" (merge of %s#%d)", repo, number)
	case !o.reviewSet && !o.dry:
		// ⛔ THE REVIEW GATE fails closed, before any network call
		// (go-fleettools/fleettools#398).
		fmt.Fprintf(stderr, "ghrelease: refusing to merge %s#%d — %s\n", repo, number, reviewgate.Missing("ghrelease"))
		return 1
	}
	var mw *mainWaiver
	switch {
	case len(o.waive) > 0 && o.evidence == "":
		fmt.Fprintf(stderr, "ghrelease: --waive needs --evidence <PR comment URL>; there is no default\n")
		return 2
	case len(o.waive) == 0 && (o.evidence != "" || o.mainEvidence != ""):
		fmt.Fprintf(stderr, "ghrelease: --evidence and --main-evidence without --waive: nothing to waive\n")
		return 2
	case len(o.waive) > 0:
		if err := waiver.Names(o.waive); err != nil {
			fmt.Fprintf(stderr, "ghrelease: %v\n", err)
			return 2
		}
		// ⛔ BEFORE ANY NETWORK CALL. ghrelease execs the ghmerge on PATH, and an
		// older one answers "unknown flag: --waive" only after every other
		// check here has run (and, for a first run, after a tag lookup and an
		// ordering lookup that were all wasted).
		if out, err := ghmergeHelp(); err != nil || !strings.Contains(out, "--waive") {
			fmt.Fprintf(stderr, "ghrelease: the ghmerge on PATH does not support --waive, so nothing was asked of GitHub.\n"+
				"ghrelease: install a current one: GOBIN=~/.local/bin go install github.com/go-gitsafe/gitsafe/cmd/ghmerge@latest\n")
			if err != nil {
				fmt.Fprintf(stderr, "ghrelease: (running `ghmerge --help` failed: %v)\n", err)
			}
			return 1
		}
		mw = &mainWaiver{names: o.waive, evidence: o.mainEvidence, number: number, tag: tag}
	}
	token, err := token(*tokenFile)
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1
	}

	// Asked BEFORE the merge. A tag that already exists cannot be moved, and
	// finding that out after merging leaves the caller with a merged pull
	// request and no release -- recoverable, but only by someone who knows
	// what half-happened.
	switch exists, sha, subject, err := tagAt(token, repo, tag); {
	case err != nil:
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1
	case exists:
		fmt.Fprintf(stderr, "ghrelease: %s already has the tag %s, and a published tag is not moved\n", repo, tag)
		fmt.Fprint(stderr, pointsAt(tag, sha, subject))
		return 1
	}

	// Asked BEFORE the merge, like the tag: a tag below the repository's highest
	// release becomes Latest and hides the new code from @latest (order.go).
	lower, prev, refusal, err := orderCheck(token, repo, tag, o.allowLower, newBudget(defaultMargin))
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "ghrelease: cannot order %s among the existing tags: %v\n", tag, err)
		return 1
	case refusal != "":
		fmt.Fprintf(stderr, "ghrelease: %s\n", refusal)
		return 1
	case lower:
		fmt.Fprintf(stderr, "ghrelease: -allow-lower: %s is below the highest release; its release will NOT be marked Latest\n", tag)
	}

	if *dry {
		// ⛔ This used to say only "would merge X, then tag its merge commit TAG",
		// which reads as "will try to merge" for a pull request that is ALREADY
		// merged — and ghmerge exits 0 on one of those, so ghrelease would have
		// gone straight on to tag it. On 2026-10-10 that wording sent someone
		// around this command to `gh api .../git/refs` with a sha read from
		// `commits/main`; main had moved under a peer's merge in the meantime, so
		// the tag landed on a commit whose checks were still running. It is the
		// fourth occurrence of the mistake in this file's header, in a new
		// spelling.
		//
		// So the dry run now NAMES THE COMMIT it would tag, which is both the
		// disambiguation and the thing a person can verify before acting.
		merged, sha, _, err := mergeState(token, repo, number)
		switch {
		case err != nil:
			// A dry run that cannot read the pull request must not pretend to
			// know. It says what it would attempt, says why it cannot be more
			// precise, and still exits 0 — refusing here would make -dry-run
			// unusable exactly when a person is being careful.
			fmt.Fprintf(stdout, "would merge %s#%d, then tag %s at its merge commit\n",
				repo, number, tag)
			fmt.Fprintf(stderr, "ghrelease: could not read whether it is already merged: %v\n", err)
			fmt.Fprintf(stderr, "ghrelease: so this did NOT name the commit it would tag\n")
			// The real run treats an unreadable state as a fresh merge and asks
			// the budget first; the dry run must reach the same verdict.
			pout, perr, refuse := budgetPreflight(token, repo, number, o.waitMain)
			fmt.Fprint(stdout, pout)
			fmt.Fprint(stderr, perr)
			if refuse {
				return 1
			}
		case merged && sha != "":
			fmt.Fprintf(stdout, "%s#%d is already merged; would tag %s at %s, its merge commit\n",
				repo, number, tag, short(sha))
			if dir != "" {
				if why, declared, err := checkNestedModule(token, repo, tag, sha, o.replaceTarget); err != nil {
					fmt.Fprintf(stderr, "ghrelease: could not read %s's go.mod at that commit: %v\n", dir, err)
				} else if why != "" {
					fmt.Fprintf(stderr, "ghrelease: would refuse %s: %s\n", tag, why)
					return 1
				} else if declared != "" {
					fmt.Fprintf(stdout, "%s is a replace target: %s/go.mod declares %s; the release notes would say so\n", tag, dir, declared)
				}
			}
		case merged:
			fmt.Fprintf(stderr, "ghrelease: %s#%d is merged and GitHub gave no merge commit; "+
				"there is nothing this could tag\n", repo, number)
			return 1
		default:
			fmt.Fprintf(stdout, "would merge %s#%d, then tag %s at the merge commit that "+
				"produces — it does not exist yet\n", repo, number, tag)
			// The same verdict the real run would reach before merging.
			pout, perr, refuse := budgetPreflight(token, repo, number, o.waitMain)
			fmt.Fprint(stdout, pout)
			fmt.Fprint(stderr, perr)
			if refuse {
				return 1
			}
		}
		if o.waitMain > 0 {
			fmt.Fprintf(stdout, "it would then wait up to %s for every workflow run on the default branch at that commit, and tag only if all succeeded (-wait-main)\n", o.waitMain)
		} else {
			fmt.Fprintf(stdout, "-wait-main 0: it would NOT wait for CI on the default branch\n")
		}
		if o.noSumdbSet {
			fmt.Fprintf(stdout, "--no-sumdb: it would NOT wait for the checksum database, and would stamp the reason in the release notes\n")
		} else if inheritedWhy != "" {
			fmt.Fprintf(stdout, "the environment opts out of the checksum database (%s): it would NOT wait, stamp that in the release notes and exit %d\n", inheritedWhy, exitSumdbUnverified)
		} else {
			fmt.Fprintf(stdout, "after the release it would wait up to %s for the checksum database to know the tag (--wait-sumdb)\n", o.waitSumdb)
		}
		return 0
	}

	issuesOpen := false
	// An already-merged pull request needs no ghmerge at all (it would only say
	// "already merged" and exit 0), so an old ghmerge cannot get in the way of
	// the rerun that tags it.
	merged, msha, _, serr := mergeState(token, repo, number)
	already := serr == nil && merged && msha != ""
	err = nil
	if already {
		fmt.Fprintf(stdout, "%s#%d is already merged\n", repo, number)
		// ghmerge is not run for it, so the review it would have asked for is
		// asked here, before the merge commit is tagged.
		if o.reviewSet {
			code, res := checkReview(token, repo, number, o.review, stdout, stderr)
			if code != 0 {
				fmt.Fprintf(stderr, "ghrelease: nothing was tagged\n")
				return code
			}
			if res.Unverified {
				stamp = reviewgate.StampUnverified("Tagged", res) + fmt.Sprintf(" (merge of %s#%d)", repo, number)
			}
		}
		// ⛔ A waiver is stamped on the pull request too, before the tag: the stamp in
		// the release notes is lost if the release call fails, and the resume
		// (-release-only) republishes without one. The record must outlive that.
		if stamp != "" {
			if err := commentPR(token, repo, number, stamp); err != nil {
				fmt.Fprintf(stderr, "ghrelease: the review waiver stamp could not be posted on %s#%d: %v\n", repo, number, err)
				fmt.Fprintf(stderr, "ghrelease: nothing was tagged\n")
				return 1
			}
		}
	} else {
		// A FRESH merge only: the resume above spends none of the budget the
		// preflight guards, and must keep working when it is low (preflight.go).
		pout, perr, refuse := budgetPreflight(token, repo, number, o.waitMain)
		fmt.Fprint(stdout, pout)
		fmt.Fprint(stderr, perr)
		if refuse {
			return 1
		}
		// Only a fresh merge runs ghmerge, so only it needs one that has the review
		// gate: an older one would answer "unknown flag" and merge nothing, and the
		// rerun that tags an already merged pull request must keep working.
		if out, err := ghmergeHelp(); err != nil || !strings.Contains(out, "--no-review") {
			fmt.Fprintf(stderr, "ghrelease: the ghmerge on PATH has no review gate (--review), so nothing was merged.\n"+
				"ghrelease: install a current one: GOBIN=~/.local/bin go install github.com/go-gitsafe/gitsafe/cmd/ghmerge@latest\n")
			return 1
		}
		err = runMerge(repo, number, mergeFlags(o), stdout, stderr)
	}
	if err == nil {
		// merged by ghmerge, or already merged
	} else if errors.Is(err, errMergedIssuesOpen) {
		// ghmerge has named the issue on stderr. The merge happened, so the
		// release goes ahead; the exit status says the job is not finished.
		issuesOpen = true
		fmt.Fprintf(stderr, "ghrelease: the pull request is merged; tagging goes ahead, but the run will exit 1 for the issue above\n")
	} else if errors.Is(err, errReviewUnread) {
		fmt.Fprintf(stderr, "ghrelease: not tagging, because the merge did not happen (something it had to read was UNREAD: the review, or the pull request's body and commits; ghmerge says which above)\n")
		return reviewgate.ExitUnread
	} else if err != nil {
		// ghmerge has already said why on stderr. Saying it twice would bury
		// its reason under this one.
		fmt.Fprintf(stderr, "ghrelease: not tagging, because the merge did not happen\n")
		return 1
	}

	sha, base, err := ownCommit(token, repo, number)
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: merged, but %v\n", err)
		fmt.Fprintf(stderr, "ghrelease: nothing was tagged; rerun the same ghrelease command, which resumes the work (a pull request already merged is tagged, not merged again)\n")
		return 1
	}
	// A nested module's tag names a module that must EXIST at the commit being
	// tagged: the go.mod there, its path, its major (nested.go). It cannot be asked
	// before the merge, which may be what adds the module, so the refusal says
	// the pull request is merged and nothing was tagged.
	replaceStamp := ""
	if dir != "" {
		why, declared, err := checkNestedModule(token, repo, tag, sha, o.replaceTarget)
		if err != nil {
			fmt.Fprintf(stderr, "ghrelease: merged, but could not read %s/go.mod at %s: %v\n", dir, short(sha), err)
			fmt.Fprintf(stderr, "ghrelease: nothing was tagged\n")
			return 1
		}
		if why != "" {
			fmt.Fprintf(stderr, "ghrelease: %s#%d is merged, but %s is not a tag of a module found at its merge commit %s: %s\n", repo, number, tag, short(sha), why)
			fmt.Fprintf(stderr, "ghrelease: nothing was tagged\n")
			return 1
		}
		if declared != "" {
			replaceStamp = replaceTargetStamp(repo, dir, declared)
			fmt.Fprintf(stdout, "%s is a replace target: %s/go.mod declares %s\n", tag, dir, declared)
		}
	}
	// A tag marks a merged, CI-GREEN default-branch commit: the pull request's
	// checks passing says nothing about the push-to-main run (maincheck.go).
	// Both paths get here -- a fresh merge and "is already merged".
	if code := waitMain(token, repo, sha, base, o.waitMain, o.noMainCI, newBudget(defaultMargin), mw, stdout, stderr); code != 0 {
		fmt.Fprintf(stderr, "ghrelease: nothing was tagged\n")
		return code
	}
	if err := createTag(token, repo, tag, sha); err != nil {
		fmt.Fprintf(stderr, "ghrelease: merged, but %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "tagged %s at %s, the merge commit of %s#%d\n", tag, short(sha), repo, number)
	// The release is part of the job: a tag without one leaves the
	// repository's Releases page, and its Latest badge, on the previous
	// version (go-gitsafe/gitsafe#59: three times on 2026-10-26).
	relStamp := stamp
	if sumdbStamp != "" {
		if relStamp != "" {
			relStamp += "\n\n"
		}
		relStamp += sumdbStamp
	}
	if replaceStamp != "" {
		if relStamp != "" {
			relStamp += "\n\n"
		}
		relStamp += replaceStamp
	}
	if err := createRelease(token, repo, tag, notes, !lower && (dir == "" || o.makeLatest), nestedPrev(dir, prev), relStamp); err != nil {
		return releaseMissing(stderr, repo, tag, err)
	}
	fmt.Fprintf(stdout, "released %s\n", tag)
	// The gradual catch-up: this repository's older tags without a release.
	// The new release is done whatever happens here, so a failure is said
	// and does not change the exit status.
	if !*noBackfill && *backfillMax > 0 {
		b := newBudget(defaultMargin)
		if _, _, err := backfillRepo(token, repo, tag, time.Time{}, *backfillMax, false, b, stdout); err != nil {
			fmt.Fprintf(stderr, "ghrelease: %s is released; catching up older tags stopped: %v\n", tag, err)
		}
	}
	// The release stands whatever follows. The checksum database lags the tag; a
	// consumer's go get fails until it knows it, so ask, as a consumer does.
	code := 0
	if o.noSumdbSet {
		fmt.Fprintf(stdout, "not waiting for the checksum database (--no-sumdb, stamped in the release notes)\n")
	} else if inheritedWhy != "" {
		fmt.Fprintf(stderr, "ghrelease: released, NOT verified on sumdb (%s): the environment opts out of the checksum database; stamped in the release notes (--no-sumdb <reason> says it on purpose)\n", inheritedWhy)
		code = exitSumdbUnverified
	} else {
		code = sumdbWait(repo, tag, o.waitSumdb, stdout, stderr)
	}
	// Open issues say 1, but never over a sumdb verdict (6, 7) that is worse news.
	if issuesOpen && code == 0 {
		return 1
	}
	return code
}

// releaseMissing says, loudly, that the tag exists and its release does not,
// and how to finish without touching the tag.
func releaseMissing(stderr io.Writer, repo, tag string, err error) int {
	fmt.Fprintf(stderr, "ghrelease: tag created, release missing: %v\n", err)
	fmt.Fprintf(stderr, "ghrelease: the tag stays where it is; finish with:\n")
	fmt.Fprintf(stderr, "  ghrelease -release-only %s %s\n", repo, tag)
	return 1
}

// resumeRelease creates the release of a tag that already exists. It never
// creates, moves or deletes a tag: a missing tag is an error.
func resumeRelease(args []string, tokenFile string, notes *string, makeLatest bool, stdout, stderr io.Writer) int {
	var repo, tag string
	var err error
	switch len(args) {
	case 1:
		tag = args[0]
		repo, err = originRepo()
	case 2:
		repo, tag = args[0], args[1]
	default:
		err = errors.New("-release-only takes [owner/repo] <tag>")
	}
	dir, _, shaped := relver.SplitTag(tag)
	if err == nil && !shaped {
		err = fmt.Errorf("%q is not a version tag; Go modules want a leading v (a nested module's tag is <dir>/vX.Y.Z)", tag)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 2
	}
	token, err := token(tokenFile)
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1
	}
	switch exists, sha, subject, err := tagAt(token, repo, tag); {
	case err != nil:
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1
	case !exists:
		fmt.Fprintf(stderr, "ghrelease: %s has no tag %s; -release-only does not create one\n", repo, tag)
		return 1
	default:
		// ⛔ The same reading on the OTHER polarity, and it is not symmetry for
		// its own sake: -release-only publishes a release FOR an existing tag,
		// so which commit that tag marks is the one fact the operator is
		// acting on, and until now nothing said it.
		fmt.Fprint(stdout, pointsAt(tag, sha, subject))
	}
	switch has, err := releaseExists(token, repo, tag); {
	case err != nil:
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1
	case has:
		fmt.Fprintf(stdout, "%s already has a release for %s; nothing to do\n", repo, tag)
		return 0
	}
	// An existing tag: Latest only if it is the newest (GitHub's "legacy"); never
	// for a nested module's, unless --make-latest.
	if err := createRelease(token, repo, tag, notes, dir == "" || makeLatest, "", ""); err != nil {
		return releaseMissing(stderr, repo, tag, err)
	}
	fmt.Fprintf(stdout, "released %s (existing tag, not moved)\n", tag)
	return 0
}

// createRelease publishes the GitHub release of an existing tag (REST
// "Create a release", POST /repos/{owner}/{repo}/releases). Without notes,
// GitHub generates them from the pull requests merged since the previous
// tag (generate_release_notes). make_latest "legacy" lets GitHub mark it
// Latest only when it is the newest by date and semantic version, so a
// patch release of an older line does not take the badge.
//
// previous, when not empty, is the previous_tag_name of the generated notes: for
// a nested module, the highest tag of ITS line, so the notes are not a diff
// against the root module's last tag.
//
// stamp, when not empty, is the public record of a waived review gate: it opens
// the notes, whether they are the caller's or GitHub's generated ones.
func createRelease(token, repo, tag string, notes *string, mayBeLatest bool, previous, stamp string) error {
	body := map[string]any{"tag_name": tag, "name": tag, "make_latest": "legacy"}
	if previous != "" && notes == nil {
		body["previous_tag_name"] = previous
	}
	if !mayBeLatest {
		body["make_latest"] = "false" // a deliberate backport (-allow-lower)
	}
	if notes != nil {
		body["body"] = *notes
		if stamp != "" {
			body["body"] = stamp + "\n\n" + *notes
		}
	} else {
		body["generate_release_notes"] = true
		if stamp != "" {
			body["body"] = stamp // GitHub puts the generated notes after it
		}
	}
	resp, err := api(token, http.MethodPost, fmt.Sprintf("%s/repos/%s/releases", apiBase, repo), body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return refused("GitHub refused the release", resp)
	}
	return nil
}

// releaseExists reports whether the tag already has a release (REST "Get a
// release by tag name").
func releaseExists(token, repo, tag string) (bool, error) {
	resp, err := api(token, http.MethodGet, fmt.Sprintf("%s/repos/%s/releases/tags/%s", apiBase, repo, tag), nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, refused("looking for the release", resp)
}

// short is the abbreviated hash a person reads.
func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// target reads the repository, the pull request number and the tag.
func target(args []string) (repo string, number int, tag string, err error) {
	switch len(args) {
	case 2:
		repo, err = originRepo()
		if err != nil {
			return "", 0, "", err
		}
		number, err = strconv.Atoi(args[0])
		tag = args[1]
	case 3:
		repo, tag = args[0], args[2]
		number, err = strconv.Atoi(args[1])
	default:
		return "", 0, "", errors.New("give a pull request number and a tag")
	}
	if err != nil {
		return "", 0, "", fmt.Errorf("%q is not a pull request number", args[len(args)-2])
	}
	if _, _, ok := relver.SplitTag(tag); !ok {
		return "", 0, "", fmt.Errorf("%q is not a version tag; Go modules want a leading v (a nested module's tag is <dir>/vX.Y.Z)", tag)
	}
	return repo, number, tag, nil
}

// nestedPrev is the previous tag to give GitHub for a nested module's notes;
// for the root module GitHub's own choice stands, as it always did.
func nestedPrev(dir, prev string) string {
	if dir == "" {
		return ""
	}
	return prev
}

// originRepo reads owner/repo from the origin remote.
func originRepo() (string, error) {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return "", errors.New("no origin remote here; name the repository")
	}
	raw := strings.TrimSpace(string(out))
	raw = strings.TrimSuffix(raw, ".git")
	if i := strings.Index(raw, "github.com"); i >= 0 {
		raw = raw[i+len("github.com"):]
		raw = strings.TrimLeft(raw, ":/")
		if strings.Count(raw, "/") == 1 {
			return raw, nil
		}
	}
	return "", fmt.Errorf("cannot read a github.com repository from the origin remote")
}

// execMerge runs ghmerge and reports whether it merged.
//
// It is exec rather than a copy of the merge rules: those live in ghmerge, and
// two copies of "when may this be merged" is exactly the kind of drift that
// ends with one of them being wrong. The exit status is taken from the process,
// where nothing can eat it.
func execMerge(repo string, number int, flags []string, stdout, stderr io.Writer) error {
	cmd := exec.Command("ghmerge", mergeArgs(flags, repo, number)...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 3 {
		return errMergedIssuesOpen
	}
	if errors.As(err, &ee) && ee.ExitCode() == reviewgate.ExitUnread {
		return errReviewUnread
	}
	return err
}

// errReviewUnread is ghmerge's exit status 5: the review could not be read. It
// is not a refusal of the review, so it keeps its own status.
var errReviewUnread = errors.New("the review could not be read")

// checkReview applies the review gate to a pull request that is already merged,
// with the head SHA GitHub reports now. It returns the exit status: 0, 1 for a
// refused review, 5 (UNREAD) for one that could not be read.
func checkReview(token, repo string, number int, raw string, stdout, stderr io.Writer) (int, reviewgate.Result) {
	get := getJSON(token)
	var pr struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := get(fmt.Sprintf("%s/repos/%s/pulls/%d", apiBase, repo, number), &pr); err != nil {
		fmt.Fprintf(stderr, "ghrelease: UNREAD: the pull request's head: %v\n", err)
		return reviewgate.ExitUnread, reviewgate.Result{}
	}
	res, err := reviewgate.Check(get, apiBase, repo, number, pr.Head.SHA, raw, pr.User.Login)
	switch {
	case reviewgate.IsUnread(err):
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return reviewgate.ExitUnread, reviewgate.Result{}
	case err != nil:
		fmt.Fprintf(stderr, "ghrelease: %v\n", err)
		return 1, reviewgate.Result{}
	}
	fmt.Fprintf(stdout, "%s#%d: %s\n", repo, number, res)
	return 0, res
}

// commentPR posts text as a comment on the pull request (REST "Create an issue
// comment").
func commentPR(token, repo string, number int, text string) error {
	resp, err := api(token, http.MethodPost, fmt.Sprintf("%s/repos/%s/issues/%d/comments", apiBase, repo, number), map[string]any{"body": text})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return refused("GitHub refused the comment", resp)
	}
	return nil
}

// mergeArgs is ghmerge's whole command line. ghrelease IS the release: the tag
// follows this merge, so ghmerge's release gate (which refuses a merge that
// nothing tags) must not refuse its own caller, and --no-release says so. The
// flags are copied, never appended to in place.
func mergeArgs(flags []string, repo string, number int) []string {
	args := append([]string{}, flags...)
	return append(args, "--no-release", "ghrelease tags this merge", repo, strconv.Itoa(number))
}

// mergeFlags is what ghrelease passes on to ghmerge: the waiver and its
// evidence, which ghmerge judges against the pull request's own head.
func mergeFlags(o options) []string {
	var f []string
	for _, w := range o.waive {
		f = append(f, "--waive", w)
	}
	if o.evidence != "" {
		f = append(f, "--evidence", o.evidence)
	}
	if o.issuesWaiverSet {
		f = append(f, "--issues-waiver", o.issuesWaiver)
	}
	if o.commitMessageSet {
		f = append(f, "--commit-message", o.commitMessage)
	}
	if o.reviewSet {
		f = append(f, "--review", o.review)
	}
	if o.noReviewSet {
		f = append(f, "--no-review", o.noReview)
	}
	return f
}

func token(path string) (string, error) {
	if path == "" {
		home, err := userHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, defaultToken)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read the token file: %w", err)
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", fmt.Errorf("the token file is empty")
	}
	return t, nil
}

// api sends a request and returns the response, with the token in a header
// where no error message can quote it.
func api(token, method, url string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := httpDo(req)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub: %w", err)
	}
	return resp, nil
}

// tagAt reports whether the tag is already published AND WHAT IT POINTS AT:
// the commit's abbreviated sha and the first line of its message, empty when
// they could not be read.
//
// ⛔⛔ THE SECOND HALF IS THE POINT, and it comes from a false deduction
// published on 2026-11-15. `go list -m -versions` answered
// "… v0.124.1 v0.125.0 v0.126.0", so v0.127.0 was the first free number — and
// from that list I concluded WHO had taken v0.126.0 and WHY, told another
// session its work "ships without a tag of its own", and was wrong: v0.126.0
// was that session's own marker, on its own merge commit. A version list says
// THAT a number is taken, never BY WHAT. One `git log -1 v0.126.0` would have
// said; nothing asked, because the refusal that mentioned the tag said nothing
// about it.
//
// So the reading goes INTO the refusal, where the operator is choosing a
// version — not into a line printed after the decision, which is read by
// nobody who has already moved on. Sibling of #41, which made the DRY RUN name
// the commit it would tag; this names the commit a refusal is about.
//
// ⛔ A decoration that fails must never soften the refusal. The tag exists the
// moment the ref is 200; everything after that is description, and each of its
// three reads may fail without changing the verdict. An annotated tag needs
// one extra hop (ref -> tag object -> commit), which is why the type is read
// rather than assumed.
func tagAt(token, repo, tag string) (exists bool, sha, subject string, err error) {
	resp, err := api(token, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/git/ref/tags/%s", apiBase, repo, tag), nil)
	if err != nil {
		return false, "", "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return false, "", "", nil
	case http.StatusOK:
	default:
		return false, "", "", refused("looking for the tag", resp)
	}

	var ref struct {
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	// A body that does not decode, or carries no object, leaves the tag
	// existing and undescribed.
	if json.NewDecoder(resp.Body).Decode(&ref) != nil || ref.Object.SHA == "" {
		return true, "", "", nil
	}
	commit := ref.Object.SHA
	if ref.Object.Type == "tag" {
		if c, ok := annotatedTarget(token, repo, commit); ok {
			commit = c
		} else {
			return true, "", "", nil
		}
	}
	return true, short(commit), commitSubject(token, repo, commit), nil
}

// annotatedTarget resolves an annotated tag object to the commit it wraps.
func annotatedTarget(token, repo, sha string) (string, bool) {
	resp, err := api(token, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/git/tags/%s", apiBase, repo, sha), nil)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var t struct {
		Object struct{ SHA string } `json:"object"`
	}
	if json.NewDecoder(resp.Body).Decode(&t) != nil || t.Object.SHA == "" {
		return "", false
	}
	return t.Object.SHA, true
}

// commitSubject is the first line of a commit's message, or "" if it cannot be
// read. A subject is description: it never decides anything.
func commitSubject(token, repo, sha string) string {
	resp, err := api(token, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/commits/%s", apiBase, repo, sha), nil)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var c struct {
		Commit struct{ Message string } `json:"commit"`
	}
	if json.NewDecoder(resp.Body).Decode(&c) != nil {
		return ""
	}
	line, _, _ := strings.Cut(c.Commit.Message, "\n")
	return strings.TrimSpace(line)
}

// pointsAt is the sentence a refusal adds under itself. It never claims more
// than was read.
func pointsAt(tag, sha, subject string) string {
	switch {
	case sha == "":
		return fmt.Sprintf("ghrelease: %s → (the commit it points at could not be read; the tag exists all the same)\n", tag)
	case subject == "":
		return fmt.Sprintf("ghrelease: %s → %s\n", tag, sha)
	}
	return fmt.Sprintf("ghrelease: %s → %s %s\n", tag, sha, subject)
}

// mergeState reads whether the pull request is merged and, if it is, the commit
// the merge produced.
//
// It is one reader for two callers — the dry run, which must not treat "not
// merged" as an error, and mergeCommit, which must. Two readers of the same
// endpoint is how one of them ends up decoding a field the other does not.
func mergeState(token, repo string, number int) (merged bool, sha, base string, err error) {
	resp, err := api(token, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/pulls/%d", apiBase, repo, number), nil)
	if err != nil {
		return false, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, "", "", refused("asking for the pull request", resp)
	}
	var pr struct {
		Merged   bool   `json:"merged"`
		MergeSHA string `json:"merge_commit_sha"`
		Base     struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return false, "", "", err
	}
	return pr.Merged, pr.MergeSHA, pr.Base.Ref, nil
}

// mergeCommit is the commit the merge produced.
//
// A squash merge makes a NEW commit, so the pull request's head sha is not it
// and tagging that would tag a commit no branch contains.
func mergeCommit(token, repo string, number int) (sha, base string, err error) {
	merged, sha, base, err := mergeState(token, repo, number)
	if err != nil {
		return "", "", err
	}
	if !merged {
		return "", "", errors.New("GitHub says the pull request is not merged")
	}
	if sha == "" {
		return "", "", errors.New("GitHub gave no merge commit")
	}
	return sha, base, nil
}

// createTag publishes a lightweight tag at sha.
func createTag(token, repo, tag, sha string) error {
	resp, err := api(token, http.MethodPost,
		fmt.Sprintf("%s/repos/%s/git/refs", apiBase, repo),
		map[string]string{"ref": "refs/tags/" + tag, "sha": sha})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return refused("GitHub refused the tag", resp)
	}
	return nil
}

// refused says which refusal an answer was, and while doing what.
//
// ⛔ It used to say only the status -- "GitHub answered 403 Forbidden
// looking for the tag" -- and a 403 from GitHub's burst limit, the usual
// one after a few merges in a row, then read as a dead credential: on
// 2026-10-04 a person was asked to reissue a token that was working, and
// twenty minutes later it was. ghmerge and ghscopes already ask
// ghauth.WhyRefused; now this does too.
func refused(doing string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return fmt.Errorf("%s: %w", doing, ghauth.WhyRefused(resp.StatusCode, resp.Header, body))
}
