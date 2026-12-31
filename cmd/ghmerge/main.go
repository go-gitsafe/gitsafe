// Command ghmerge merges one pull request, and only on evidence that it passed.
//
// It exists because "nothing is failing" is not "everything passed", and the
// difference is invisible in the obvious command. `gh pr checks` prints
// "no checks reported on the 'x' branch" and exits; a shell loop that filters
// for lines that are not "pass" then finds nothing wrong and merges. That has
// happened here.
//
// There are two ways a pull request reports no checks, and both are worth
// stopping on:
//
//   - the workflows have not started yet, which is a race with the machine;
//   - the pull request CANNOT be merged, so GitHub never created the merge ref
//     the workflows would run against, and no workflow will ever run. The
//     symptom is silence, and silence reads like success.
//
// So this refuses unless a check actually ran, every one that ran concluded
// successfully, and GitHub itself says the pull request is mergeable.
//
//	ghmerge 42                     # in a repository with an origin remote
//	ghmerge go-gitsafe/gitsafe 42
//	ghmerge -squash=false 42       # merge commit rather than squash
//	ghmerge -delete-branch=false 42
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/cliflags"
	"github.com/go-gitsafe/gitsafe/darwingate"
	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/go-gitsafe/gitsafe/issuegate"
	"github.com/go-gitsafe/gitsafe/reviewgate"
	"github.com/go-gitsafe/gitsafe/waiver"
	"github.com/spf13/cobra"
)

// defaultToken is the file the token is read from, under the home directory.
const defaultToken = ".github-token"

var (
	osExit      = os.Exit
	userHomeDir = os.UserHomeDir
	// apiBase is a variable so a test can answer as GitHub would. What this
	// tool does with the answer is the whole of it.
	apiBase = "https://api.github.com"

	// mergeableWait is how long to pause between asking GitHub again whether a
	// pull request can be merged. A variable so a test can shorten it; nothing
	// else changes it.
	mergeableWait = 3 * time.Second

	// patience is how long --wait allows this command to spend waiting out a
	// refusal GitHub itself said to wait out. Zero refuses at once, which is
	// what this command has always done.
	patience time.Duration
	// waitLog is where the waiting says what it is doing, so a person watching
	// a terminal is never left wondering whether it hung. io.Discard until
	// execute hands it the command's stderr.
	waitLog io.Writer = io.Discard
	// sleep and now are seams: every interesting case here is about a clock,
	// and a test that had to spend ten real minutes would not be written.
	sleep = time.Sleep
	now   = time.Now
	// gitOutput asks git something, as a seam.
	gitOutput = func(args ...string) (string, error) {
		out, err := exec.Command("git", args...).Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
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
	squash, del bool
	tokenFile   string
	wait        time.Duration
	// waive and evidence: see package waiver. A check that never started may
	// be waived on a local run recorded as a comment on the pull request.
	waive    []string
	evidence string
	// issuesWaiver lets the merge go ahead over an issue mentioned without a
	// keyword; issuesWaiverSet says the flag was given, so that an EMPTY reason
	// can be refused rather than read as "no waiver". See package issuegate.
	issuesWaiver    string
	issuesWaiverSet bool
	// noRelease lets a pull request that changes Go code in a tagged module be
	// merged without a tag (a series whose later pull request carries it, or
	// ghrelease, which tags); noReleaseSet says the flag was given, so an EMPTY
	// reason is refused. See release.go.
	noRelease    string
	noReleaseSet bool
	// review and noReview: the REVIEW GATE, see package reviewgate. One of the
	// two is required; the *Set flags say a flag was given, so an EMPTY value is
	// refused rather than read as "not given".
	// commitMessage replaces the squash commit's message (closecheck.go);
	// commitMessageSet says the flag was given, an empty message being valid.
	commitMessage    string
	commitMessageSet bool
	review           string
	reviewSet        bool
	noReview         string
	noReviewSet      bool
}

// RootCmd returns the command, for tests to drive with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command {
	o := options{}
	c := &cobra.Command{
		Use:   "ghmerge [flags] [owner/repo] <number>",
		Short: "Merge a pull request once it is mergeable, with the token kept out of argv",
		Long: "Merge a pull request once it is mergeable, with the token kept out of argv.\n\n" +
			darwingate.Help,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.issuesWaiverSet = cmd.Flags().Changed("issues-waiver")
			o.noReleaseSet = cmd.Flags().Changed("no-release")
			o.commitMessageSet = cmd.Flags().Changed("commit-message")
			o.reviewSet = cmd.Flags().Changed("review")
			o.noReviewSet = cmd.Flags().Changed("no-review")
			if code := execute(args, o, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return cliflags.Status(code)
			}
			return nil
		},
	}
	f := c.Flags()
	f.BoolVar(&o.squash, "squash", true, "squash the commits into one")
	f.BoolVar(&o.del, "delete-branch", true, "delete the head branch after merging, after retargeting every open pull request "+
		"based on it onto this one's base (GitHub would close them); a retarget that fails keeps the branch and exits 4")
	f.StringVar(&o.tokenFile, "token-file", "", "the file holding the token (default ~/"+defaultToken+")")
	f.DurationVar(&o.wait, "wait", 0,
		"spend up to this long waiting out a refusal GitHub said to wait out (0: refuse at once)")
	f.StringArrayVar(&o.waive, "waive", nil, "waive this check, which must have NEVER STARTED (no runner acquired, no step run); repeatable; "+
		"needs --evidence. A check that ran and failed is never waived")
	f.StringVar(&o.evidence, "evidence", "", "URL of the pull request comment, written by you, that holds the full SHA of the commit "+
		"judged: the record of the local run that stands in for the waived check (required with --waive)")
	f.StringVar(&o.issuesWaiver, "issues-waiver", "", "merge although the body mentions an open issue without `Closes`/`Fixes`/`Resolves` or `Refs` in front of it; "+
		"the reason is posted as a comment on the pull request. There is no default and an empty reason is refused")
	f.StringVar(&o.commitMessage, "commit-message", "", "the squash commit's message (its title stays the pull request's title and number), sent to GitHub in place of the repository's default, "+
		"which is built from the commits' messages. The way out of a closing keyword in a COMMIT message that the pull request's text contradicts: "+
		"the commits are then not what the merge carries, so they are not judged, and this message is. Needs --squash. "+
		"The closing-keyword check (a keyword its own sentence denies, or an issue one text closes and another says stays open) is refused with exit 1 and cannot be waived: fix the text")
	f.StringVar(&o.noRelease, "no-release", "", "merge although this pull request changes Go code (a non-test .go file, go.mod, go.sum) in a module that has vX.Y.Z tags, "+
		"which `ghrelease OWNER/REPO N vX.Y.Z` would merge AND tag; for a series whose later pull request carries the tag. "+
		"The reason is printed. There is no default and an empty reason is refused")
	f.StringVar(&o.review, "review", "", "REVIEW EVIDENCE, required unless --no-review is given (the default fails closed): the URL of a review or comment on THIS pull request "+
		"(https://github.com/OWNER/REPO/pull/N#pullrequestreview-ID, #issuecomment-ID or #discussion_rID). Its body must hold the pull request's FULL 40-character head SHA "+
		"(as GitHub reports it, never retyped) and a line `Verdict: MERGE`, `Verdict: MERGE-OK`, `Verdict: SOUND` or `Verdict: APPROVE` (upper case, alone on its line; prose is never read for a verdict); "+
		"DEFECT or BLOCK anywhere refuses, and so does a review that is not APPROVED or COMMENTED (a PENDING one is private). "+
		"Its author must differ from the author of the head commit. If they are the same account (AI reviewers post under the author's), a `Reviewed-by: <N> agent(s), <model(s)>` line "+
		"turns the refusal into a WAIVER stamped on the pull request as merged WITHOUT independent review: an ATTESTATION, not proof of identity. "+
		"If that summary links 2 to 10 per-agent verdict comments of THIS pull request, all by the summary's own account, each readable, named by the API as on this pull request, bound to the full head SHA, with an approving `Verdict:` line "+
		"and its own `Reviewer-agent: <id> (<model>)` line (id and model in [A-Za-z0-9._:-], at most 64 characters; distinct ids), the output and the stamp say it was reviewed by N independent adversarial AI agents (attested by those comments, not proven by identity) "+
		"instead of NOT independent. The first 10 linked comments are always read and a DEFECT, BLOCK or other non-approving verdict in any of them refuses, whatever the order or the account; a comment whose Verdict lines are only DEFECT or CHANGES is skipped, and named in the output, only when it is bound to an older full SHA (no abbreviation of the head), on this pull request, by the citing review's account, and it and the citing review carry the same explicit `Reviewer-agent:` line (a BLOCK, alone or beside them, is never skipped); a comment with an unparseable Verdict line is skipped under the same account and Reviewer-agent conditions only when every such line BEGINS with an upper-case APPROVE, MERGE, MERGE-OK or SOUND followed by `.` or `!` or the end of the line, and the same comment also holds a clean Verdict line with that same word, and the text after the `.` or `!` holds no hedge word (never, don't, without, unless, until, but, however, if, after, before, once, pending, except, wait, hold, retract, conditional, premature, needs; or a negator, not/no/never/n't/cannot/can not, in a sentence that is only negators and yet, or that holds merge, ready, land, ship, approve or release). The authority is the superseding clean review by the same Reviewer-agent on the same head; this prose scan is best-effort defence in depth (any other value, such as `block`, `REJECT`, `DO NOT MERGE`, `MERGE after the fix` or `APPROVE if CI passes`, refuses), its other Verdict lines are approving and agree, no refusal word (block, defect, defects, changes, reject, rejected, do not merge; case, look-alike letters and zero-width characters folded) appears anywhere in its body, and it names the head or a 40-hex SHA that is a commit of this pull request (a random SHA or one of another branch does not count, an abbreviation neither binds nor refuses, and the same holds for the DEFECT/CHANGES case, a deliberate tightening: an older head dropped by a force-push now refuses); "+
		"with more than 10 links nothing is upgraded; any other doubt (including an unreadable comment, which is ignored) keeps the NOT independent wording. A linked comment refuses, naming it and each line, unless the lines meant as `Reviewer-agent:` are exactly one well-formed line, or there are none. A line is meant as one when its letters begin with the key, whatever wraps it (Markdown, HTML, a link, backticks, look-alike or invisible letters), in any case and whatever follows it; a `>`-quoted line is ignored, as for `Verdict:`, and so is a code span followed by prose. It is checked before a comment is skipped as superseded, as is the citing summary; this holds with no Verdict line too (a copied `Reviewer-agent: <id> (<model>)` template refuses). "+
		"The merge is bound to the reviewed head: the request carries its SHA and the merge is refused if the head moved. "+
		"A review that cannot be read is UNREAD: refused, exit status 5, never a pass")
	f.StringVar(&o.noReview, "no-review", "", "merge without review evidence; the reason is posted as a comment on the pull request. "+
		"There is no default, an empty reason is refused, and it cannot be combined with --review")
	return c
}

func execute(args []string, o options, stdout, stderr io.Writer) int {
	squash, del, tokenFile := &o.squash, &o.del, &o.tokenFile
	patience, waitLog = o.wait, stderr
	switch {
	case len(o.waive) > 0 && o.evidence == "":
		fmt.Fprintf(stderr, "ghmerge: --waive needs --evidence <PR comment URL>; there is no default\n")
		return 2
	case len(o.waive) == 0 && o.evidence != "":
		fmt.Fprintf(stderr, "ghmerge: --evidence without --waive: nothing to waive\n")
		return 2
	}
	if o.issuesWaiverSet && strings.TrimSpace(o.issuesWaiver) == "" {
		fmt.Fprintf(stderr, "ghmerge: --issues-waiver needs a reason; there is no default and an empty one is refused\n")
		return 2
	}
	if o.commitMessageSet && !*squash {
		fmt.Fprintf(stderr, "ghmerge: --commit-message replaces the SQUASH commit's message; with --squash=false every commit is carried as it is\n")
		return 2
	}
	if o.noReleaseSet && strings.TrimSpace(o.noRelease) == "" {
		fmt.Fprintf(stderr, "ghmerge: --no-release needs a reason; there is no default and an empty one is refused\n")
		return 2
	}
	if err := waiver.Names(o.waive); err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 2
	}
	reviewWhy := ""
	switch {
	case o.reviewSet && o.noReviewSet:
		fmt.Fprintf(stderr, "ghmerge: --review and --no-review are opposites; give one\n")
		return 2
	case o.reviewSet && strings.TrimSpace(o.review) == "":
		fmt.Fprintf(stderr, "ghmerge: --review needs the URL of a review; there is no default and an empty one is refused\n")
		return 2
	case o.noReviewSet:
		why, err := reviewgate.Waiver(o.noReview)
		if err != nil {
			fmt.Fprintf(stderr, "ghmerge: %v\n", err)
			return 2
		}
		reviewWhy = why
	}
	repo, number, err := target(args)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		fmt.Fprintf(stderr, "usage: ghmerge [flags] [owner/repo] <number>\n")
		return 2
	}
	// ⛔ THE REVIEW GATE fails closed, before any network call: neither flag is a
	// refusal, never a default (go-fleettools/fleettools#398).
	if !o.reviewSet && !o.noReviewSet {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, reviewgate.Missing("ghmerge"))
		return 1
	}
	path := *tokenFile
	if path == "" {
		home, err := userHomeDir()
		if err != nil {
			fmt.Fprintf(stderr, "ghmerge: %v\n", err)
			return 1
		}
		path = filepath.Join(home, defaultToken)
	}
	token, err := ghauth.Read(path)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 1
	}

	pr, err := pullRequest(token, repo, number)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 1
	}
	// ⛔ THE REVIEW GATE, read-only and before anything is written -- and before
	// "already merged", which would otherwise answer 0 to a call whose review was
	// never read: the review must name THIS head commit, so it is judged against
	// the SHA GitHub reports now. An unreadable review is not a verdict: exit
	// status 5, never a pass.
	reviewed := pr.Head.SHA // the one commit the merge below may merge
	unverified := ""
	byAgents := false // the unverified review is backed by per-agent verdict comments
	if o.reviewSet {
		res, err := reviewgate.Check(func(u string, into any) error { return get(token, u, into) },
			apiBase, repo, number, pr.Head.SHA, o.review, pr.User.Login)
		switch {
		case reviewgate.IsUnread(err):
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %v\n", repo, number, err)
			return reviewgate.ExitUnread
		case err != nil:
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %v\n", repo, number, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s#%d: %s\n", repo, number, res)
		if res.Unverified {
			unverified = reviewgate.StampUnverified("Merged", res)
			byAgents = res.Agents > 0
		}
	}
	if pr.Merged {
		fmt.Fprintf(stdout, "%s#%d is already merged\n", repo, number)
		return 0
	}
	if pr.State != "open" {
		fmt.Fprintf(stderr, "ghmerge: %s#%d is %s\n", repo, number, pr.State)
		return 1
	}
	// ⛔ THE RELEASE GATE, read-only and before anything is written. See release.go.
	if o.noReleaseSet {
		fmt.Fprintf(stdout, "%s#%d: --no-release: %s\n", repo, number, strings.TrimSpace(o.noRelease))
	} else if why := checkRelease(token, repo, pr, number); why != "" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, why)
		return 1
	}

	// ⛔ mergeable: null is GitHub still THINKING, not an answer.
	//
	// It computes mergeability lazily, and the request that asks for it is
	// what starts the job. Right after a sibling pull request in the same
	// repository merges, every other one goes back to null -- and null sails
	// past the check below, which only refuses an explicit false. The merge
	// then fails with a bare "405 Method Not Allowed" that names no cause.
	//
	// That happened fifteen times in one afternoon's sweep across this fleet,
	// always in a repository where several dependency pull requests were
	// merged in sequence. Waiting a few seconds and asking again is the whole
	// fix; the answer arrived on the first retry every time it was done by
	// hand.
	for try := 0; (pr.Mergeable == nil || pr.MergeableState == "unknown") && try < 5; try++ {
		time.Sleep(mergeableWait)
		if pr, err = pullRequest(token, repo, number); err != nil {
			fmt.Fprintf(stderr, "ghmerge: %v\n", err)
			return 1
		}
	}
	// ⛔ The reviewed commit is the one merged: the head may have moved while
	// GitHub was thinking, and a review of A says nothing about B.
	if pr.Head.SHA != reviewed {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — the head moved from %s to %s since it was judged; "+
			"nothing was merged. Review the new head and run again.\n", repo, number, reviewed, pr.Head.SHA)
		return 1
	}
	if pr.Mergeable == nil || pr.MergeableState == "unknown" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — GitHub has not decided "+
			"whether it can be merged (mergeable is still null after 15s). It computes that "+
			"lazily and a sibling merge resets it; try again shortly.\n", repo, number)
		return 1
	}

	runs, err := checks(token, repo, pr.Head.SHA)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 1
	}
	// GitHub has TWO of these and they are different APIs. check-runs is what
	// Actions writes; the Status API is what everything else writes, and a
	// gate that reads one of them reports "all green" over a red half.
	sts, err := statuses(token, repo, pr.Head.SHA)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 1
	}
	// Asked for ONLY when something is red, which keeps the ordinary green
	// merge at the calls it has always made: the hourly budget is shared with
	// Renovate and every other session on this machine.
	// A waiver narrows what is judged: (a) the named checks must exist on this
	// commit and (b) must never have started. (c), every OTHER check green, is
	// the ordinary gate below, run over what is left; (d), the evidence, is
	// checked after it and before anything is written.
	waived := o.waive
	all := runs
	if len(waived) > 0 {
		if runs, err = waivable(token, repo, runs, waived); err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %v\n", repo, number, err)
			return 1
		}
	}
	// The macOS rule (package darwingate): required for a darwin-specific
	// module, not held against any other one.
	runs, notMac, macWhy, macCode := macGate(token, repo, pr.Head.SHA, all, runs, waived)
	if macWhy != "" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, macWhy)
		return macCode
	}
	for _, n := range notMac {
		fmt.Fprintf(stdout, "%s#%d: %s was never started, and the module has no darwin-specific code: not required\n", repo, number, n)
	}
	var excused map[int64]bool
	if anyRed(runs) {
		excused, err = dispensations(token, repo, pr.Head.SHA)
		if err != nil {
			fmt.Fprintf(stderr, "ghmerge: %v\n", err)
			return 1
		}
	}
	why, advisory := refuse(pr, runs, sts, excused)
	if why != "" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, why)
		return 1
	}
	for _, a := range advisory {
		fmt.Fprintf(stdout, "%s#%d: %s — ADVISORY, the workflow run that produced "+
			"it concluded success, so the repository does not gate on it\n", repo, number, a)
	}
	if len(advisory) > 0 {
		fmt.Fprintf(stdout, "%s#%d: %d check(s), %d status(es), green but for the "+
			"%d advisory lane(s) above\n", repo, number, len(runs), len(sts), len(advisory))
	} else {
		fmt.Fprintf(stdout, "%s#%d: %d check(s), %d status(es), all green\n", repo, number, len(runs), len(sts))
	}
	// ⛔ THE ISSUES GATE. Read-only, and before the first write below: a
	// pull request that mentions an open issue without saying what happens to
	// it is refused here, so nothing has been stamped or merged.
	gh := ghIssues{token}
	verdict, err := issuegate.Classify(gh, pr.Body, repo)
	if err != nil {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — issues gate: %v\n", repo, number, err)
		return 1
	}
	// ⛔ THE CROSS-REPOSITORY CLOSE GATE. GitHub reads closing keywords in the
	// title, the body AND every commit message, and a squash commit carries the
	// commits' text to the default branch: a close of ANOTHER repository's item
	// happens there, whatever this tool's issues gate decided about the body.
	squashMsg := o.squashMessage(pr, number)
	texts, err := prTexts(token, repo, number, pr, squashMsg)
	if err != nil {
		// An unreadable listing is not "no commit says anything": exit 5, like
		// every other thing this tool could not read.
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — UNREAD: %v\n", repo, number, err)
		return reviewgate.ExitUnread
	}
	// ⛔ ONE LIST for both gates below: the texts GitHub will read for what is
	// actually sent, the squash message included (judgedTexts).
	judged := judgedTexts(texts, squashMsg)
	if why := crossCloseRefusal(repo, judged); why != "" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, why)
		return 1
	}
	// ⛔ THE CLOSING-KEYWORD CONSISTENCY GATE. See closecheck.go.
	closes, why := closeCheck(repo, judged, squashMsg, *squash)
	if why != "" {
		fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, why)
		return 1
	}
	fmt.Fprint(stdout, closesReport(repo, number, closes))
	issuesWaived := false
	if why := verdict.Refusal(); why != "" {
		if !o.issuesWaiverSet {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — %s\n", repo, number, why)
			return 1
		}
		issuesWaived = true
	}
	if len(waived) > 0 {
		// (d), then the stamp: the last thing that can refuse and the first thing
		// written. The waiver is never silent.
		id, err := waiver.ParseEvidence(o.evidence, repo, number)
		if err == nil {
			err = waiver.CheckEvidence(func(u string, into any) error { return get(token, u, into) },
				apiBase, repo, number, id, pr.Head.SHA)
		}
		if err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — waiver of %s: %v\n", repo, number, quoted(waived), err)
			return 1
		}
		stamp := waiver.Stamp("Merged", waived, o.evidence, pr.Head.SHA)
		if err := comment(token, repo, number, stamp); err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — the waiver stamp could not be posted: %v\n", repo, number, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s#%d: WAIVED %s (never started); stamp posted\n", repo, number, quoted(waived))
	}
	if issuesWaived {
		if err := comment(token, repo, number, issuegate.WaiverStamp(o.issuesWaiver)); err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — the issues waiver stamp could not be posted: %v\n", repo, number, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s#%d: issues gate WAIVED for %s; stamp posted\n", repo, number, issueNames(verdict.Unclassed))
	}
	if o.noReviewSet {
		// Public, and before the merge, like every waiver here.
		stamp := reviewgate.Stamp("Merged", reviewWhy) + " (head " + pr.Head.SHA + ")"
		if err := comment(token, repo, number, stamp); err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — the review waiver stamp could not be posted: %v\n", repo, number, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s#%d: review gate WAIVED (--no-review): %s; stamp posted\n", repo, number, reviewWhy)
	}
	if unverified != "" {
		if err := comment(token, repo, number, unverified+" (head "+reviewed+")"); err != nil {
			fmt.Fprintf(stderr, "ghmerge: refusing to merge %s#%d — the stamp of the review without independence could not be posted: %v\n", repo, number, err)
			return 1
		}
		if byAgents {
			fmt.Fprintf(stdout, "%s#%d: the review rests on independent per-agent verdict comments, attested not proven; stamp posted\n", repo, number)
		} else {
			fmt.Fprintf(stdout, "%s#%d: the review is not independent of the head author; stamp posted\n", repo, number)
		}
	}
	// The merge carries the reviewed SHA: GitHub itself refuses (409) a head that moved.
	mergeSHA, err := merge(token, repo, number, *squash, reviewed, squashMsg)
	if err != nil {
		if len(waived) > 0 || o.noReviewSet || unverified != "" {
			// The stamp above says "Merged"; correct the record if it did not.
			_ = comment(token, repo, number, "The merge stamped above did NOT happen: "+err.Error())
		}
		fmt.Fprintf(stderr, "ghmerge: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "merged\n")
	// The issues this body closes must be closed now, by GitHub or by us. The
	// exit status is decided at the end, so the branch is still tidied.
	unclosed := issuesAfterMerge(gh, verdict, repo, number, mergeSHA, stdout, stderr)
	retargetFailed := false
	if *del {
		// ⛔ The head branch of a pull request from a FORK lives in the
		// contributor's repository, not this one. Deleting it is not this
		// tool's business, and the URL it would have used names THIS
		// repository with THAT branch's name -- so a fork branch called
		// `main`, or any name this repository also uses, aimed the delete
		// at our own branch of that name. Seen for real: merging an
		// outside pull request whose head ref was `main` sent a DELETE at
		// go-ansible/template's own main, and only GitHub's refusal to
		// delete a default branch stopped it.
		switch head := pr.Head.Repo.FullName; {
		case head == "":
			fmt.Fprintf(stdout, "the head repository is gone, so there is no branch to delete\n")
		case !strings.EqualFold(head, repo):
			fmt.Fprintf(stdout, "branch %s left alone: it is in %s, not %s\n", pr.Head.Ref, head, repo)
		case !retargetStacked(token, repo, pr.Head.Ref, pr.Base.Ref, stdout, stderr):
			// ⛔ Deleting a branch closes every open pull request based on
			// it. They were not all moved, so the branch stays.
			retargetFailed = true
		default:
			gone, err := deleteBranch(token, repo, pr.Head.Ref)
			switch {
			case err != nil:
				// Not fatal: the merge is what mattered, and a branch left
				// behind is tidied by anyone. Saying so is better than
				// failing after the irreversible half already happened.
				fmt.Fprintf(stderr, "ghmerge: the branch was left behind: %v\n", err)
			case gone:
				fmt.Fprintf(stdout, "branch %s deleted\n", pr.Head.Ref)
			default:
				// 422 means the ref was not there to delete. Reporting that
				// as "deleted" is how this tool claimed to have removed a
				// branch that is still standing.
				fmt.Fprintf(stdout, "branch %s was already gone\n", pr.Head.Ref)
			}
		}
	}
	if retargetFailed {
		return exitRetargetFailed
	}
	if unclosed > 0 {
		return exitIssueNotClosed
	}
	return 0
}

// refuse says why this pull request must not be merged, or "" when it may be.
//
// The order is deliberate: mergeability first, because a pull request that
// cannot be merged is ALSO the one that never gets checks, and reporting the
// silence rather than the cause would send a reader looking at the wrong thing.
// It also hands back the lanes it EXCUSED, because a dispensation must never be
// silent: a lane quietly marked `continue-on-error` to get a merge through has
// to be visible in this tool's output, not inferred from it going quiet.
func refuse(pr *pr, runs []checkRun, sts []status, excused map[int64]bool) (string, []string) {
	if pr.Mergeable != nil && !*pr.Mergeable {
		return "GitHub says it cannot be merged (conflicts, most likely) — " +
			"and that is also why it has no checks: with no merge ref, no workflow runs", nil
	}
	if pr.Draft {
		return "it is a draft. GitHub will not merge one, and saying so here is " +
			"better than a 405 that names nothing", nil
	}
	// ⛔ mergeable:true does NOT mean "may be merged now".
	//
	// The two fields answer different questions and this tool read only the
	// first. A pull request held by branch protection -- a required review, a
	// required check that has not reported -- is mergeable:true with
	// mergeable_state:"blocked", passes every test above, and comes back from
	// the merge call as a bare "405 Method Not Allowed" that names no cause
	// and reads like a token problem.
	//
	// Only the states that MEAN something are named. "clean" is the ordinary
	// yes. "unstable" is a yes with a non-required check failing, and this
	// tool judges checks itself a few lines down, so it is left to that rather
	// than refused twice with different words. Anything else unknown is
	// allowed through, because inventing a refusal for a state GitHub adds
	// later would block work over a word this code has never seen.
	switch pr.MergeableState {
	case "blocked":
		return "branch protection is holding it: mergeable is true but " +
			"mergeable_state is \"blocked\", which means a required review or a " +
			"required check has not been satisfied. Merging it is a person's call", nil
	case "behind":
		return "the branch is behind its base and this repository requires them " +
			"up to date. Update it first — its checks ran against an older base " +
			"than the one it would land on", nil
	case "draft":
		return "GitHub reports it as a draft", nil
	}
	if len(runs) == 0 {
		return "no check has run against it. Nothing failing is not everything passing: " +
			"either the workflows have not started yet, or there is no merge ref for them to run against", nil
	}
	var bad, advisory []string
	for _, r := range runs {
		switch {
		case r.Status != "completed":
			bad = append(bad, fmt.Sprintf("%s is %s", r.Name, r.Status))
		case r.Conclusion == "success" || r.Conclusion == "neutral" || r.Conclusion == "skipped":
			// green
		case excused[r.CheckSuite.ID]:
			advisory = append(advisory, fmt.Sprintf("%s %s", r.Name, r.Conclusion))
		default:
			bad = append(bad, fmt.Sprintf("%s %s", r.Name, r.Conclusion))
		}
	}
	// A commit status is written by whatever wrote it -- Renovate, a bot, a
	// deploy -- and carries no Status field: state is the whole answer.
	//
	// The one that actually turns up here is renovate/artifacts, and it means
	// Renovate could not update the lock files it was asked to. That is the
	// stale-go.sum failure, arriving as a signal this gate used to drop on
	// the floor: two of thirty open pull requests sampled across the fleet
	// carried a commit status at all, and both were that one, failing, on a
	// pull request whose check runs were green.
	for _, st := range sts {
		if st.State != "success" {
			bad = append(bad, fmt.Sprintf("%s %s", st.Context, st.State))
		}
	}
	if len(bad) > 0 {
		return strings.Join(bad, ", "), advisory
	}
	return "", advisory
}

// target reads the repository and pull-request number from the arguments,
// falling back to the origin remote of the repository this is run in.
func target(args []string) (repo string, number int, err error) {
	switch len(args) {
	case 1:
		repo, err = originRepo()
		if err != nil {
			return "", 0, err
		}
	case 2:
		repo = args[0]
		args = args[1:]
	default:
		return "", 0, errors.New("give a pull-request number")
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n <= 0 {
		return "", 0, fmt.Errorf("%q is not a pull-request number", args[0])
	}
	return repo, n, nil
}

// originRepo reads owner/repo out of the origin remote.
//
// GitHub is reached by more shapes than one, and a tool that knows only the
// https one refuses to work in half the repositories on this machine:
//
//	https://github.com/owner/repo.git
//	git@github.com:owner/repo.git
//	ssh://git@github.com/owner/repo.git
//	ssh://git@ssh.github.com:443/owner/repo.git    (port 443, for a firewall)
//
// The last one is why this was rewritten: it is what a machine behind a
// firewall that blocks port 22 uses, and it was the shape this tool met on its
// first real day.
//
// So the parsing is done by structure rather than by prefix: take everything
// after the host, and keep the last two path elements.
func originRepo() (string, error) {
	raw, err := gitOutput("remote", "get-url", "origin")
	if err != nil {
		return "", errors.New("no repository given and no origin remote to ask")
	}
	return repoFromURL(raw)
}

// repoFromURL is originRepo's arithmetic, so it can be tested against every
// shape without a repository for each.
func repoFromURL(raw string) (string, error) {
	s := strings.TrimSuffix(strings.TrimSpace(raw), ".git")
	if s == "" {
		return "", errors.New("the origin remote has no URL")
	}
	// scp-like: git@host:owner/repo
	if i := strings.Index(s, ":"); i >= 0 && !strings.Contains(s[:i], "/") {
		if j := strings.Index(s, "://"); j < 0 {
			s = s[i+1:]
		}
	}
	// Anything with a scheme: drop it and the host, port and all.
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		j := strings.Index(rest, "/")
		if j < 0 {
			return "", fmt.Errorf("cannot read owner/repo out of the origin remote")
		}
		s = rest[j+1:]
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("cannot read owner/repo out of the origin remote")
	}
	owner, repo := parts[len(parts)-2], parts[len(parts)-1]
	if owner == "" || repo == "" {
		return "", fmt.Errorf("cannot read owner/repo out of the origin remote")
	}
	return owner + "/" + repo, nil
}

// repoFromRemote reads owner/repo out of a remote URL, in every spelling git
// writes one: scp-like (git@github.com:owner/repo), https, and ssh:// with the
// userinfo in front. The third is what `git remote add` writes when it is given
// an ssh:// URL and it is not a rare shape -- every repository in this fleet has
// one -- so a parser that handles only the first two refuses the common case.
func repoFromRemote(url string) (string, error) {
	url = strings.TrimSuffix(strings.TrimSpace(url), ".git")
	// Everything after the host, whichever separator follows it.
	if i := strings.Index(url, "github.com"); i >= 0 {
		url = strings.TrimLeft(url[i+len("github.com"):], ":/")
	}
	if strings.Count(url, "/") != 1 || url == "" {
		return "", fmt.Errorf("cannot read owner/repo out of the origin remote")
	}
	return url, nil
}

type pr struct {
	State  string `json:"state"`
	Merged bool   `json:"merged"`
	Draft  bool   `json:"draft"`
	Body   string `json:"body"`
	Title  string `json:"title"`
	// User is who opened the pull request: a reviewer who is that account is not
	// independent, whatever e-mail the head commit carries.
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	// ChangedFiles is how many files the pull request changes, to tell a file
	// list read in full from one cut short (see release.go).
	ChangedFiles int `json:"changed_files"`
	// Commits is how many commits the pull request has, to tell a complete
	// commit listing from a capped one (closecheck.go). 0 when not reported.
	Commits   int   `json:"commits"`
	Mergeable *bool `json:"mergeable"`
	// MergeableState answers a different question from Mergeable, on the same
	// object this tool already fetches. Mergeable is "does it apply cleanly";
	// MergeableState is "may it be merged right now". A pull request behind a
	// required review is mergeable:true, mergeable_state:"blocked".
	MergeableState string `json:"mergeable_state"`
	Head           struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
		// Repo is the repository the head BRANCH lives in, which is not
		// this repository when the pull request comes from a fork. GitHub
		// always sends it; it is null only for a head whose fork has been
		// deleted, and then there is nothing to delete either.
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	// Base is where it would land, and where a pull request stacked on this
	// one's head branch is moved once this one is merged.
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type checkRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	StartedAt  string `json:"started_at"`
	// CheckSuite is how a check run is joined to the workflow run that
	// produced it: the run object carries the same id as check_suite_id.
	// Nothing else in either object links them.
	CheckSuite struct {
		ID int64 `json:"id"`
	} `json:"check_suite"`
}

func pullRequest(token, repo string, number int) (*pr, error) {
	var out pr
	if err := get(token, fmt.Sprintf("%s/repos/%s/pulls/%d", apiBase, repo, number), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// status is an entry from the Status API, which predates check runs and is
// still what a non-Actions reporter writes. It has no Status field at all: a
// status is created in its final state, or in "pending" and replaced later.
type status struct {
	Context string `json:"context"`
	State   string `json:"state"`
}

// anyRed reports whether a check run is neither green nor still running, which
// is the only case where a dispensation could change the verdict. A run still
// in progress is already a refusal on its own and needs no extra call.
func anyRed(runs []checkRun) bool {
	for _, r := range runs {
		if r.Status == "completed" &&
			r.Conclusion != "success" && r.Conclusion != "neutral" && r.Conclusion != "skipped" {
			return true
		}
	}
	return false
}

// dispensations returns the check suites whose own workflow run concluded
// SUCCESS -- which, for a suite holding a failed job, means that job carried
// `continue-on-error`.
//
// ⛔ WHY THIS IS NOT A SECOND OPINION TO WEIGH AGAINST THE CHECK RUNS.
//
// GitHub concludes a workflow run `success` with a failed job only in that one
// case. So the run's conclusion is not a softer reading of the same evidence:
// it is the REPOSITORY stating which of its own lanes gate. The check runs
// cannot carry that, because a dispensed job still reports `failure` as a check
// run -- which is what makes the failure visible, and is the entire point of an
// advisory lane.
//
// Measured on go-gfx/gfx#74, head 12757cb: twelve check runs SUCCESS, one
// FAILURE (`arch loong64 (qemu)`), and run 38218557261 that produced all
// thirteen concluded `success`. Before this, that pull request could never be
// merged by this tool, although the lane was red on purpose -- it watches an
// open upstream compiler bug (golang/go#81147) and is meant to report, not to
// block. Every advisory lane in the fleet had the same problem.
//
// A run that has not finished dispenses nothing: only `completed` plus
// `success` counts, so a suite still building is judged by its check runs as
// before.
func dispensations(token, repo, sha string) (map[int64]bool, error) {
	var out struct {
		Runs []struct {
			CheckSuiteID int64  `json:"check_suite_id"`
			Status       string `json:"status"`
			Conclusion   string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	url := fmt.Sprintf("%s/repos/%s/actions/runs?head_sha=%s&per_page=100", apiBase, repo, sha)
	if err := get(token, url, &out); err != nil {
		return nil, err
	}
	excused := map[int64]bool{}
	for _, r := range out.Runs {
		if r.Status == "completed" && r.Conclusion == "success" {
			excused[r.CheckSuiteID] = true
		}
	}
	return excused, nil
}

// statuses reads the COMBINED status for a commit, which already collapses
// repeated postings of one context down to the latest.
func statuses(token, repo, sha string) ([]status, error) {
	var out struct {
		Statuses []status `json:"statuses"`
	}
	url := fmt.Sprintf("%s/repos/%s/commits/%s/status?per_page=100", apiBase, repo, sha)
	if err := get(token, url, &out); err != nil {
		return nil, err
	}
	return out.Statuses, nil
}

func checks(token, repo, sha string) ([]checkRun, error) {
	const per = 100
	var all []checkRun
	for page := 1; ; page++ {
		var out struct {
			Total     int        `json:"total_count"`
			CheckRuns []checkRun `json:"check_runs"`
		}
		url := fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=%d&page=%d", apiBase, repo, sha, per, page)
		if err := get(token, url, &out); err != nil {
			return nil, err
		}
		all = append(all, out.CheckRuns...)
		// ⛔ A page that is not followed drops check runs, and the ones it
		// drops are as likely to be the failing ones as any other. A tool
		// whose whole job is to refuse a merge must not stop reading early.
		if len(out.CheckRuns) == 0 || len(all) >= out.Total {
			break
		}
	}
	return latestPerName(all), nil
}

// latestPerName keeps one run per name: the most recent.
//
// ⛔ GitHub returns EVERY run for the commit, including the one a re-run
// replaced. Measured on go-filesystems.github.io#15: two runs named "current /
// the landing names what the organisation has" on one SHA — a failure at
// 15:14:32 from a scanner version that no longer exists, and the success at
// 15:15:28 that replaced it. Reading both refuses a pull request that GitHub
// itself, branch protection and `gh pr checks` all call green, and it refuses
// every pull request that was ever red and re-run, which is most of them.
//
// The status API has no such problem, and the reason is worth keeping: this
// tool reads the COMBINED status, which already collapses repeated postings of
// one context down to the latest. Nothing collapsed the check runs.
//
// A name is the whole key, which is what branch protection matches on too. Two
// different workflows that give a job the same name are already indistinguishable
// to a required-checks rule, so this is not a new limit — but it is a limit.
func latestPerName(runs []checkRun) []checkRun {
	best := make(map[string]checkRun, len(runs))
	for _, r := range runs {
		prev, seen := best[r.Name]
		if !seen || newer(r, prev) {
			best[r.Name] = r
		}
	}
	out := slices.Collect(maps.Values(best))
	// The API's order is not promised, and a tool that names what failed must
	// name it the same way twice.
	slices.SortFunc(out, func(a, b checkRun) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// newer answers whether a started later than b. started_at is what GitHub
// orders by, and the id breaks a tie — two runs of one name in the same second
// are still two runs, and the later id is the later one.
func newer(a, b checkRun) bool {
	if a.StartedAt != b.StartedAt {
		return a.StartedAt > b.StartedAt
	}
	return a.ID > b.ID
}

// retrying runs ask, and when GitHub refuses with an answer that says WHEN to
// try again, waits that long and asks once more — for as long as --wait allows.
//
// ⛔ WHY THIS EXISTS. On 2026-11-01 two pull requests, 23 checks and 2 checks,
// all green, could not be merged: GitHub answered 403 and this command said so
// and stopped. The refusal CARRIED its own remedy — the instant the window
// reopens — and the person then had to hold that clock in their head and come
// back to it. Three sessions did that in one night. A tool that can read the
// deadline can also wait for it.
//
// ⚠ IT IS OPT-IN, AND IT HAS TO BE. Retrying a write that GitHub refused is
// exactly the behaviour its documentation warns about ("continuing to make
// requests while you are rate limited may result in the banning of your
// integration"), and the hourly budget here is shared with the fleet's Renovate
// runners. So nothing retries unless a person asked for it, nothing retries
// sooner than GitHub's own instant, and a refusal that waiting cannot fix — a
// dead credential, a 404 — is returned at once however large --wait is.
func retrying(ask func() error) error {
	deadline := now().Add(patience)
	for {
		err := ask()
		var refusal *ghauth.Refusal
		if err == nil || patience == 0 || !errors.As(err, &refusal) || !refusal.Again {
			return err
		}
		// ⛔ THE WAIT COMES FROM THE REFUSAL, NOT FROM SUBTRACTING At HERE.
		// Refusal.Wait is measured against the clock GitHub itself wrote the
		// answer with (its `Date` header); `At.Sub(now())` is only right when
		// this host's clock agrees, and a 403 on this machine was once read as
		// a wait of over an hour because it did not. The library offered the
		// skew-free number and this command was recomputing the skewed one.
		pause := refusal.Wait
		if pause <= 0 {
			// ⛔ AN INSTANT ALREADY GONE BY IS NOT "RETRY NOW". A refusal whose
			// reset is in the past means the clock this read is stale, and
			// retrying on it is a loop that spends the shared budget hammering
			// a window that is still shut. GitHub's floor for a refusal with no
			// usable deadline is "at least one minute", so that is the floor
			// here too.
			//
			// ⚠ And only HERE: flooring every short pause at a minute would
			// make a window that reopens in ten seconds cost sixty, which is
			// waiting longer than the refusal asked for.
			pause = time.Minute
		}
		if now().Add(pause).After(deadline) {
			return fmt.Errorf("%w — and --wait %s does not reach it", err, patience)
		}
		fmt.Fprintf(waitLog, "ghmerge: %v\n", err)
		fmt.Fprintf(waitLog, "ghmerge: waiting %s, until %s, because that is what GitHub's own answer says\n",
			pause.Round(time.Second), now().Add(pause).Format(time.TimeOnly))
		sleep(pause)
	}
}

func get(token, url string, into any) error {
	return retrying(func() error { return getOnce(token, url, into) })
}

func getOnce(token, url string, into any) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		// A transport error can quote the URL but never a header, so nothing
		// here can carry the token.
		return fmt.Errorf("asking GitHub: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// ⛔ WHICH REFUSAL IT WAS. See ghauth.WhyRefused: this command is the one
		// that MEETS the burst limit, since merging is the write a person does
		// several times in a row, and it was the one saying nothing about it.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return ghauth.Refused(resp.StatusCode, resp.Header, body, ghauth.Now(resp.Header, now()))
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// merge merges and returns the merge commit's SHA, as GitHub answers it ("" if
// the answer carried none).
func merge(token, repo string, number int, squash bool, head string, msg *squashMessage) (sha string, err error) {
	err = retrying(func() error {
		var e error
		sha, e = mergeOnce(token, repo, number, squash, head, msg)
		return e
	})
	return sha, err
}

// mergeOnce sends the merge. head is the commit that was judged: it goes in the
// request as "sha", so GitHub refuses a head that moved since. msg, when not
// nil, is the squash commit's title and message (see closecheck.go); nil leaves
// the choice to the repository's setting.
func mergeOnce(token, repo string, number int, squash bool, head string, msg *squashMessage) (string, error) {
	method := "merge"
	if squash {
		method = "squash"
	}
	fields := map[string]string{"merge_method": method, "sha": head}
	if msg != nil {
		fields["commit_title"], fields["commit_message"] = msg.Title, msg.Body
	}
	body, _ := json.Marshal(fields)
	req, err := http.NewRequest(http.MethodPut,
		fmt.Sprintf("%s/repos/%s/pulls/%d/merge", apiBase, repo, number), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", fmt.Errorf("merging: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		// ⚠ The wrapping keeps "GitHub refused the merge:" in front of the
		// sentence, and errors.As still reaches the Refusal underneath it — so
		// retrying sees the deadline a reader sees.
		return "", fmt.Errorf("GitHub refused the merge: %w",
			ghauth.Refused(resp.StatusCode, resp.Header, body, ghauth.Now(resp.Header, now())))
	}
	var done struct {
		SHA string `json:"sha"`
	}
	// The merge happened; an answer that cannot be read only costs the SHA.
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&done)
	return done.SHA, nil
}

func quoted(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "'" + n + "'"
	}
	return strings.Join(q, ", ")
}

// waivable checks conditions (a) and (b) of the waiver rule and returns the
// check runs WITHOUT the waived ones, for the ordinary gate to judge (c). It
// refuses by naming the condition that failed. Nothing here writes.
func waivable(token, repo string, runs []checkRun, waived []string) ([]checkRun, error) {
	byName := map[string]checkRun{}
	for _, r := range runs {
		byName[r.Name] = r
	}
	getter := func(u string, into any) error { return get(token, u, into) }
	drop := map[string]bool{}
	for _, name := range waived {
		r, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("--waive %q: no check of that name exists on this commit (condition a)", name)
		}
		job, err := waiver.FetchJob(getter, apiBase, repo, r.ID)
		if err != nil {
			return nil, fmt.Errorf("--waive %q: reading its job: %w", name, err)
		}
		if ok, why := waiver.NeverStarted(job); !ok {
			return nil, fmt.Errorf("--waive %q: %s (condition b)", name, why)
		}
		drop[name] = true
	}
	var rest []checkRun
	for _, r := range runs {
		if !drop[r.Name] {
			rest = append(rest, r)
		}
	}
	return rest, nil
}

// comment posts a comment on the pull request (REST "Create an issue comment").
func comment(token, repo string, number int, text string) error {
	body, _ := json.Marshal(map[string]string{"body": text})
	return retrying(func() error {
		req, err := http.NewRequest(http.MethodPost,
			fmt.Sprintf("%s/repos/%s/issues/%d/comments", apiBase, repo, number), bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return fmt.Errorf("commenting: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			return ghauth.Refused(resp.StatusCode, resp.Header, b, ghauth.Now(resp.Header, now()))
		}
		return nil
	})
}

// deleteBranch removes ref from repo. It reports whether the branch was
// actually deleted: GitHub answers 204 when it removed one and 422 when
// there was none to remove, and both are acceptable outcomes -- but they
// are not the same thing, and this used to collapse them into a nil error
// that the caller announced as "deleted".
func deleteBranch(token, repo, ref string) (deleted bool, err error) {
	req, err := http.NewRequest(http.MethodDelete,
		fmt.Sprintf("%s/repos/%s/git/refs/heads/%s", apiBase, repo, ref), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return true, nil
	case http.StatusUnprocessableEntity:
		return false, nil
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return false, ghauth.WhyRefused(resp.StatusCode, resp.Header, body)
	}
}
