package main

import (
	"strings"
	"testing"
)

const repoName = "go-gitsafe/gitsafe"

func refused(t *testing.T, h *hub, args ...string) string {
	t.Helper()
	h.serve(t)
	code, _, errb := try(t, append([]string{repoName, "1"}, args...)...)
	if code != 1 || h.merged || len(h.writes) != 0 {
		t.Fatalf("exit %d, merged %v, writes %v:\n%s", code, h.merged, h.writes, errb)
	}
	return errb
}

func mustContain(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q:\n%s", w, got)
		}
	}
}

// rouge#18: the body denies its own keyword, and GitHub closed the issue.
func TestANegatedKeywordInTheBodyRefusesBeforeAnyWrite(t *testing.T) {
	h := newHub("It does **not** fix #17 — the rule is transcribed from the gem.")
	errb := refused(t, h)
	mustContain(t, errb, "go-gitsafe/gitsafe#17", "the body", "denies", "does **not** fix #17", "no waiver")
}

// fft#151: the body says Refs, a commit says Closes.
func TestACommitClosingWhatTheBodyRefsRefusesAndNamesTheCommit(t *testing.T) {
	h := newHub("Refs #122")
	h.commits = []string{"plan\n\nCloses #122"}
	errb := refused(t, h)
	mustContain(t, errb, "go-gitsafe/gitsafe#122", "commit 0000000", "closes it", "the body says it stays open",
		"--commit-message", "reword the commit")
}

func TestTheIssuesWaiverDoesNotWaiveIt(t *testing.T) {
	h := newHub("This does not close #2.")
	refused(t, h, "--issues-waiver", "because")
}

func TestAnUnambiguousClosePassesAndIsListed(t *testing.T) {
	h := newHub("Closes #7")
	h.issues["go-gitsafe/gitsafe#7"] = "open"
	h.autoShut["go-gitsafe/gitsafe#7"] = true
	h.commits = []string{"do it\n\nCloses #7"}
	h.serve(t)
	code, out, errb := try(t, repoName, "1")
	if code != 0 || !h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
	mustContain(t, out, "the merge will close, by closing keyword: go-gitsafe/gitsafe#7 (body)")
}

func TestNoKeywordIsSaidSo(t *testing.T) {
	h := newHub("Refs #7")
	h.issues["go-gitsafe/gitsafe#7"] = "open"
	h.serve(t)
	code, out, errb := try(t, repoName, "1")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	mustContain(t, out, "closes no issue")
}

func TestAnUnreadableListingIsUnreadExitFive(t *testing.T) {
	h := newHub("Closes #7")
	h.commitsFail = true
	h.serve(t)
	code, _, errb := try(t, repoName, "1")
	if code != 5 || h.merged || len(h.writes) != 0 {
		t.Fatalf("exit %d, merged %v, writes %v", code, h.merged, h.writes)
	}
	mustContain(t, errb, "UNREAD")
}

// A listing shorter than the pull request's own count is not "the others say
// nothing".
func TestAnIncompleteListingIsUnreadExitFive(t *testing.T) {
	h := newHub("Refs #7")
	h.commits = []string{"one"}
	h.prCommits = 3
	h.serve(t)
	code, _, errb := try(t, repoName, "1")
	if code != 5 || h.merged || len(h.writes) != 0 {
		t.Fatalf("exit %d, merged %v, writes %v", code, h.merged, h.writes)
	}
	mustContain(t, errb, "UNREAD", "read 1 of the pull request's 3")
}

func TestACompleteListingPasses(t *testing.T) {
	h := newHub("Refs #7")
	h.commits = []string{"one", "two"}
	h.prCommits = 2
	h.issues["go-gitsafe/gitsafe#7"] = "open"
	h.serve(t)
	if code, _, errb := try(t, repoName, "1"); code != 0 || !h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

// The way out that does not rewrite history: the squash message is ours.
func TestCommitMessageReplacesTheCommitsInTheJudgementAndInTheRequest(t *testing.T) {
	h := newHub("Refs #122")
	h.commits = []string{"plan\n\nCloses #122"}
	h.issues["go-gitsafe/gitsafe#122"] = "open"
	h.serve(t)
	code, out, errb := try(t, repoName, "1", "--commit-message", "plan: the whole change\n\nRefs #122")
	if code != 0 || !h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
	mustContain(t, out, "closes no issue")
	mustContain(t, h.mergeBody, `"commit_message":"plan: the whole change\n\nRefs #122"`, `"commit_title":`, `(#1)`)
}

// The supplied message is judged like any text.
func TestCommitMessageIsJudgedToo(t *testing.T) {
	h := newHub("Refs #122")
	h.commits = []string{"plan"}
	errb := refused(t, h, "--commit-message", "Closes #122")
	mustContain(t, errb, "squash message")
}

// GitHub links the issue from the pull request's own description, whatever the
// squash message says (docs: "Linking a pull request to an issue"), so a message
// of our own never clears a keyword that the BODY denies.
func TestCommitMessageDoesNotClearANegatedKeywordInTheBody(t *testing.T) {
	h := newHub("This does not fix #122.")
	h.commits = []string{"plan"}
	errb := refused(t, h, "--commit-message", "plan: the whole change\n\nRefs #122")
	mustContain(t, errb, "its own sentence denies", "body")
}

// An early commit says Refs, the body closes: the normal life of a branch.
func TestBodyClosesAndAnEarlierCommitSaysRefsIsMerged(t *testing.T) {
	h := newHub("Closes #122")
	h.commits = []string{"wip\n\nRefs #122"}
	h.issues["go-gitsafe/gitsafe#122"] = "open"
	h.serve(t)
	code, out, errb := try(t, repoName, "1")
	if code != 0 || !h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
	mustContain(t, out, "go-gitsafe/gitsafe#122")
}

func TestCommitMessageNeedsSquash(t *testing.T) {
	h := newHub("x")
	h.serve(t)
	code, _, errb := try(t, "--squash=false", "--commit-message", "m", repoName, "1")
	if code != 2 || h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
}

func TestWithoutCommitMessageTheRequestKeepsGitHubsDefault(t *testing.T) {
	h := newHub("Refs #7")
	h.issues["go-gitsafe/gitsafe#7"] = "open"
	h.serve(t)
	if code, _, errb := try(t, repoName, "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if strings.Contains(h.mergeBody, "commit_message") || strings.Contains(h.mergeBody, "commit_title") {
		t.Errorf("merge request carries a message: %s", h.mergeBody)
	}
}

// Honest texts, with a keyword in code, are not refused.
func TestHonestTextsPass(t *testing.T) {
	h := newHub("Closes #7\n\nThe syntax is `Closes #9`.\n\n```\nFixes #10\n```\n\nRefs #8")
	for _, n := range []string{"7", "8"} {
		h.issues["go-gitsafe/gitsafe#"+n] = "open"
		h.autoShut["go-gitsafe/gitsafe#"+n] = n == "7"
	}
	h.commits = []string{"Fixes #7"}
	h.serve(t)
	if code, _, errb := try(t, repoName, "1"); code != 0 || !h.merged {
		t.Fatalf("exit %d: %s", code, errb)
	}
}
