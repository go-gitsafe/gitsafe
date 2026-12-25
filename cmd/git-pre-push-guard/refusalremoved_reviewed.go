package main

// The one route by which an agent may publish a Refusal-Removed trailer: the
// commit that carries it has been reviewed, on the open pull request of the
// pushed branch, by two agents who each name the commit and quote the trailer
// (user decision, 2026-12-25). Nothing the pusher writes into the commit is
// evidence; the evidence is read from GitHub.
//
// What this proves, and what it does not. Every agent of the fleet posts under
// one GitHub account, so two reviews are an attestation, not a proof of two
// reviewers: anybody who can post under a trusted account can type the lines.
// They are, however, public, on the record of the pull request, and bound to the
// full SHA of the commit and to the text of the removal.
//
// Every doubt refuses: a remote that is not github.com, a ref that is not a
// branch, no or more than one open pull request, any request that fails or is
// refused (401, 403, 404, rate limit), a listing that cannot be followed to its
// end, a body that cannot be decoded.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/go-gitsafe/gitsafe/reviewgate"
)

// ghReader answers a GET of an api.github.com path. The real one is ghsaCall,
// which reads the token FILE and keeps the push's deadline; tests give a fake.
type ghReader interface {
	get(path string) (int, http.Header, []byte, error)
}

type ghFileReader struct{}

func (ghFileReader) get(path string) (int, http.Header, []byte, error) { return ghsaCall(path) }

// reviewSource is the reader the judge uses; a var so the tests replace it.
var reviewSource ghReader = ghFileReader{}

const (
	// minReviewers is how many distinct reviewer ids a commit needs.
	minReviewers = 2
	// maxReviewPages bounds every listing: a listing that goes on past it is
	// not read to its end, hence refused.
	maxReviewPages = 20
	// maxReasons bounds the rejected reviews a refusal explains.
	maxReasons = 6
)

// reviewItem is one issue comment or pull-request review.
type reviewItem struct {
	what        string // "comment" or "review"
	id          int64
	body        string
	state       string // reviews only
	association string
	at          time.Time
}

// trusted says the author of a review belongs to the repository: on a public
// repository anybody can comment, and a stranger's words are not evidence.
func trusted(association string) bool {
	switch association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// assessReview says which reviewer body attests the removal of the trailers
// values from the commit sha: its id, lower-cased, or why it does not.
func assessReview(body, sha string, values []string) (id string, why []string) {
	agent, _, ok := reviewgate.ReviewerAgent(body)
	if !ok {
		why = append(why, "no single `Reviewer-agent: <id> (<model>)` line")
	}
	if err := reviewgate.NamesSHA(body, sha); err != nil {
		why = append(why, "it does not hold the full 40-character SHA of the commit")
	}
	if _, err := reviewgate.ApprovingVerdict(body, sha); err != nil {
		why = append(why, "no approving `Verdict:` line ("+err.Error()+")")
	}
	if !reviewgate.Attests(body) {
		why = append(why, "no `Reviewed-by: <N> agent(s), <model(s)>` line")
	}
	seen := reviewgate.Uncommented(body)
	for _, v := range values {
		if v == "" || !strings.Contains(seen, v) {
			why = append(why, "it does not quote the trailer value verbatim: "+strconv.Quote(v))
		}
	}
	if len(why) > 0 {
		return "", why
	}
	return strings.ToLower(agent), nil
}

// judgeItems decides from the reviews of a pull request whether the commit sha,
// committed at committed and carrying the trailer values, is reviewed. ids are
// the distinct reviewers that attest it; the error says why it is not enough.
func judgeItems(items []reviewItem, sha string, committed time.Time, values []string) (ids []string, err error) {
	seen := map[string]bool{}
	var reasons []string
	note := func(it reviewItem, s string) {
		if len(reasons) < maxReasons {
			reasons = append(reasons, fmt.Sprintf("%s %d: %s", it.what, it.id, s))
		}
	}
	for _, it := range items {
		// A review that was dismissed says nothing; a pending one was not submitted.
		if it.state == "DISMISSED" || it.state == "PENDING" {
			continue
		}
		if it.at.IsZero() {
			return nil, fmt.Errorf("the %s %d has no readable date", it.what, it.id)
		}
		if it.at.Before(committed) {
			if _, _, ok := reviewgate.ReviewerAgent(it.body); ok {
				note(it, "it is older than the commit")
			}
			continue
		}
		// An objection made since the commit exists stands against the push,
		// whoever makes it and whatever the number of approvals.
		if it.state == "CHANGES_REQUESTED" || reviewgate.RefusingVerdict(it.body) {
			return nil, fmt.Errorf("the %s %d objects (a CHANGES_REQUESTED review, or a `Verdict:` line that is not approving)", it.what, it.id)
		}
		if !trusted(it.association) {
			note(it, "its author is not an owner, member or collaborator of the repository")
			continue
		}
		id, why := assessReview(it.body, sha, values)
		if len(why) > 0 {
			note(it, strings.Join(why, "; "))
			continue
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) >= minReviewers {
		return ids, nil
	}
	msg := fmt.Sprintf("%d qualifying reviewer(s), %d distinct ids needed", len(ids), minReviewers)
	if len(ids) > 0 {
		msg += " (found: " + strings.Join(ids, ", ") + ")"
	}
	for _, r := range reasons {
		msg += "\n        " + r
	}
	return ids, errors.New(msg)
}

// listAll reads every page of a GitHub array listing, or fails.
func listAll[T any](r ghReader, path string) ([]T, error) {
	var all []T
	for page := 0; path != ""; page++ {
		if page == maxReviewPages {
			return nil, fmt.Errorf("the listing goes on past %d pages: it was not read to its end", maxReviewPages)
		}
		status, hdr, body, err := r.get(path)
		if err != nil {
			return nil, fmt.Errorf("GET %s: %w", path, err)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("GET %s: GitHub answered %d: %v", path, status, ghauth.WhyRefused(status, hdr, body))
		}
		var got []T
		if err := json.Unmarshal(body, &got); err != nil || got == nil {
			return nil, fmt.Errorf("GET %s: the answer is not a list", path)
		}
		all = append(all, got...)
		next, ok := nextPath(hdr)
		if !ok {
			return nil, fmt.Errorf("GET %s: the next page is not on the API host, so it was left unread", path)
		}
		path = next
	}
	return all, nil
}

type apiComment struct {
	ID                int64     `json:"id"`
	Body              string    `json:"body"`
	State             string    `json:"state"`
	AuthorAssociation string    `json:"author_association"`
	CreatedAt         time.Time `json:"created_at"`
	SubmittedAt       time.Time `json:"submitted_at"`
}

type apiPull struct {
	Number int `json:"number"`
	Head   struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// reviewedPull is the single open pull request of a branch and its reviews.
type reviewedPull struct {
	url   string
	items []reviewItem
}

// readPull finds the one open pull request of owner/repo whose head is branch of
// that same repository, and reads all its comments and reviews. With an error,
// the url is set when the pull request was found.
func readPull(r ghReader, owner, repo, branch string) (reviewedPull, error) {
	base := "/repos/" + owner + "/" + repo
	pulls, err := listAll[apiPull](r, base+"/pulls?state=open&per_page=100&head="+url.QueryEscape(owner+":"+branch))
	if err != nil {
		return reviewedPull{}, err
	}
	var numbers []int
	for _, p := range pulls {
		if p.Head.Ref == branch && p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, owner+"/"+repo) && p.Number > 0 {
			numbers = append(numbers, p.Number)
		}
	}
	if len(numbers) != 1 {
		return reviewedPull{}, fmt.Errorf("%d open pull requests of %s/%s have the branch %q as their head; exactly one is needed", len(numbers), owner, repo, branch)
	}
	n := strconv.Itoa(numbers[0])
	out := reviewedPull{url: "https://github.com/" + owner + "/" + repo + "/pull/" + n}
	comments, err := listAll[apiComment](r, base+"/issues/"+n+"/comments?per_page=100")
	if err != nil {
		return out, err
	}
	reviews, err := listAll[apiComment](r, base+"/pulls/"+n+"/reviews?per_page=100")
	if err != nil {
		return out, err
	}
	for _, c := range comments {
		out.items = append(out.items, reviewItem{what: "comment", id: c.ID, body: c.Body, association: c.AuthorAssociation, at: c.CreatedAt})
	}
	for _, c := range reviews {
		out.items = append(out.items, reviewItem{what: "review", id: c.ID, body: c.Body, state: c.State, association: c.AuthorAssociation, at: c.SubmittedAt})
	}
	return out, nil
}

// reviewedPush is the commits of one pushed ref that carry trailers.
type reviewedPush struct {
	remoteRef string
	found     []removalAnswer
}

// committerDate is the committer date of a commit, as git holds it.
func committerDate(sha string) (time.Time, error) {
	out, err := gitOutput("--no-replace-objects", "show", "-s", "--no-show-signature", "--format=%ct", sha+"^{commit}")
	if err != nil {
		return time.Time{}, fmt.Errorf("git could not read the committer date of %s: %w", sha, err)
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("the committer date of %s is not a number", sha)
	}
	return time.Unix(sec, 0), nil
}

// reviewedRemovals judges every trailer-carrying commit of the push against the
// reviews on GitHub. It returns nil only when every one is reviewed, after
// saying on stderr on what evidence; otherwise the error names what is missing
// and what was read.
func reviewedRemovals(remoteURL string, pushes []reviewedPush, stderr io.Writer) error {
	owner, repo, ok := githubRepo(remoteURL)
	if !ok {
		return errors.New("the remote is not a github.com repository, so no review can be read")
	}
	defer func(saved time.Time) { ghsaDeadline = saved }(ghsaDeadline)
	ghsaDeadline = ghsaClock().Add(ghsaTotal)

	var said []string
	for _, p := range pushes {
		branch, isBranch := strings.CutPrefix(p.remoteRef, "refs/heads/")
		if !isBranch || branch == "" {
			return fmt.Errorf("%s is not a branch, so it has no pull request to carry the reviews", p.remoteRef)
		}
		pull, err := readPull(reviewSource, owner, repo, branch)
		if err != nil {
			if pull.url != "" {
				return fmt.Errorf("pull request %s: %w", pull.url, err)
			}
			return err
		}
		var order []string
		values := map[string][]string{}
		for _, a := range p.found {
			if _, ok := values[a.commit]; !ok {
				order = append(order, a.commit)
			}
			values[a.commit] = append(values[a.commit], a.line)
		}
		for _, sha := range order {
			committed, err := committerDate(sha)
			if err != nil {
				return err
			}
			ids, err := judgeItems(pull.items, sha, committed, values[sha])
			if err != nil {
				return fmt.Errorf("pull request %s, commit %s: %w", pull.url, sha, err)
			}
			said = append(said, fmt.Sprintf("git-pre-push-guard: %s trailer of %s published on the reviews of %s (%s)", removalTrailerKey, sha, pull.url, strings.Join(ids, ", ")))
		}
	}
	for _, s := range said {
		fmt.Fprintln(stderr, s)
	}
	return nil
}
