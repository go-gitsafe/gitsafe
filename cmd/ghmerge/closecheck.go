package main

// THE CLOSING-KEYWORD CONSISTENCY GATE.
//
// GitHub closes an issue when KEYWORD + reference appears in the pull request's
// description or in a commit message that reaches the default branch, and it
// never reads the sentence: "It does not fix #17" closed #17, and so did a body
// saying `Refs #122` over a commit saying `Closes #122`. The issues gate
// (issuegate.Classify) asks whether the author said what happens to each issue
// they mention; THIS gate asks whether what the texts say agrees with itself.
// It refuses, before any write, when for one issue
//
//  1. a closing keyword is denied by its own sentence ("does not close #2"); or
//  2. one text closes it while another text, or another line, says it stays
//     open (`Refs #N`, "#N stays open"), except that an earlier commit saying
//     `Refs #N` under a title or body that closes it is the normal life of a
//     branch and passes (issuegate.Closings).
//
// It is its own file because it is its own check; ghrelease runs this very
// binary to merge, so it needs no copy of it.
//
// ⛔ NOT CAUGHT, and not guessable: "which closes #14" in a roadmap line is
// byte-for-byte what an honest `Closes #14` looks like. It passes, and it
// closes (go-numerics/integrate#19). The report printed on success lists every
// issue the merge will close, so that line is at least read once, by a person,
// before it is too late to read it.

import (
	"fmt"
	"strings"

	"github.com/go-gitsafe/gitsafe/issuegate"
)

// squashMessage is the squash commit's title and message, when --commit-message
// replaces GitHub's default.
type squashMessage struct{ Title, Body string }

func (o options) squashMessage(p *pr, number int) *squashMessage {
	if !o.commitMessageSet {
		return nil
	}
	return &squashMessage{Title: fmt.Sprintf("%s (#%d)", p.Title, number), Body: o.commitMessage}
}

// maxCommitPages bounds the commit listing: 100 per page. GitHub's listing
// stops at maxListedCommits, so the third page is the last one that can hold
// anything.
const maxCommitPages = 3

// maxListedCommits is what GitHub lists of a pull request's commits.
const maxListedCommits = 250

// judgedTexts is THE list every closing-keyword gate reads: the title, the body
// and, unless a squash message replaces them (a squash does not carry the
// commits), the commits, plus the squash message itself. One list, so that no
// gate reads the commits a squash drops, and none misses the message that is
// sent.
func judgedTexts(texts []issuegate.Source, msg *squashMessage) []issuegate.Source {
	srcs := make([]issuegate.Source, 0, len(texts)+1)
	for _, s := range texts {
		if msg != nil && strings.HasPrefix(s.Where, "commit ") {
			continue
		}
		srcs = append(srcs, s)
	}
	if msg != nil {
		srcs = append(srcs, issuegate.Source{Where: "squash message", Text: msg.Title + "\n\n" + msg.Body})
	}
	return srcs
}

// prTexts reads every text GitHub reads for closing keywords: the title, the
// body and each commit message. An incomplete listing is an ERROR, never a
// shorter list: a commit that was not read is a commit that may close an issue.
// With a squash message the commits are not read, and need not be countable.
func prTexts(token, repo string, number int, p *pr, msg *squashMessage) ([]issuegate.Source, error) {
	srcs := []issuegate.Source{{Where: "title", Text: p.Title}, {Where: "body", Text: p.Body}}
	if msg != nil {
		return srcs, nil
	}
	// A pull request that does not say how many commits it has cannot be told
	// complete: that is an unread answer, not an empty one.
	if p.Commits <= 0 {
		return nil, fmt.Errorf("reading the commits: the pull request did not say how many it has (commits=%d)", p.Commits)
	}
	if p.Commits > maxListedCommits {
		return nil, fmt.Errorf("reading the commits: the pull request has %d, GitHub lists at most %d; "+
			"pass --commit-message <text> to merge with a message of your own, the commits then not being judged",
			p.Commits, maxListedCommits)
	}
	n := 0
	for page := 1; page <= maxCommitPages; page++ {
		var commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		url := fmt.Sprintf("%s/repos/%s/pulls/%d/commits?per_page=100&page=%d", apiBase, repo, number, page)
		if err := get(token, url, &commits); err != nil {
			return nil, fmt.Errorf("reading the commits: %w", err)
		}
		for _, c := range commits {
			sha := c.SHA
			if len(sha) > 7 {
				sha = sha[:7]
			}
			srcs = append(srcs, issuegate.Source{Where: "commit " + sha, Text: c.Commit.Message})
			n++
		}
		if len(commits) < 100 {
			break
		}
	}
	// The pull request says how many commits it has; GitHub's listing stops at
	// 250. Fewer read than there are is a list that cannot be trusted.
	if n != p.Commits {
		return nil, fmt.Errorf("reading the commits: read %d of the pull request's %d", n, p.Commits)
	}
	return srcs, nil
}

// closeCheck judges srcs, the list judgedTexts built. It returns the issues the
// merge will close and, when the texts disagree, the refusal.
func closeCheck(repo string, srcs []issuegate.Source, msg *squashMessage, squash bool) ([]issuegate.Closing, string) {
	closes, findings := issuegate.Closings(srcs, repo)
	if len(findings) == 0 {
		return closes, ""
	}
	var parts []string
	for _, f := range findings {
		parts = append(parts, describeFinding(f, squash, msg != nil))
	}
	return closes, fmt.Sprintf("closing keywords: GitHub would close an issue that the text says stays open "+
		"(it matches the keyword and the reference and does not read the sentence). %s "+
		"This check has no waiver: make the texts say the same thing", strings.Join(parts, " "))
}

func describeFinding(f issuegate.Finding, squash, hasMsg bool) string {
	isCommit := strings.HasPrefix(f.Where, "commit ")
	var b strings.Builder
	if f.Negated {
		fmt.Fprintf(&b, "%s: the %s has a closing keyword that its own sentence denies: %q.", f.Ref, f.Where, f.Sentence)
		fmt.Fprintf(&b, " Rewrite it without the keyword (`Refs %s`, or \"does not address %s\" ...).", f.Ref, f.Ref)
	} else {
		fmt.Fprintf(&b, "%s: the %s closes it (%q) but the %s says it stays open (%q).",
			f.Ref, f.Where, f.Sentence, f.OtherWhere, f.OtherSentence)
		fmt.Fprintf(&b, " If it is to stay open, replace the keyword with `Refs %s` in the %s; if it is to close, say so in the %s.",
			f.Ref, f.Where, f.OtherWhere)
	}
	if isCommit && !hasMsg {
		if squash {
			b.WriteString(" The commit is carried by the squash: pass --commit-message <text> to merge with a message of your own (the commits are then not judged, the message is), or reword the commit.")
		} else {
			b.WriteString(" The commit is carried as it is by this merge: reword it.")
		}
	}
	return b.String()
}

// closesReport says what the merge will close, by the text. GitHub closes only
// those still open; the issues gate reports what it did after the merge.
func closesReport(repo string, number int, closes []issuegate.Closing) string {
	if len(closes) == 0 {
		return fmt.Sprintf("%s#%d: no closing keyword: the merge closes no issue\n", repo, number)
	}
	var names []string
	for _, c := range closes {
		names = append(names, fmt.Sprintf("%s (%s)", c.Ref, c.Where))
	}
	return fmt.Sprintf("%s#%d: the merge will close, by closing keyword: %s\n", repo, number, strings.Join(names, ", "))
}
