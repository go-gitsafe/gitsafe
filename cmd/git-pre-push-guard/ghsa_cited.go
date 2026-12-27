package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// A repository advisory published in a repository of ANOTHER organisation is
// public ("Anyone can access any published security advisory on a public
// repository", GitHub REST, repository security advisories) yet absent from
// the global database, and no listing of the pushed repository's organisation
// holds it. When the pushed text cites it by URL,
//
//	https://github.com/<owner>/<repo>/security/advisories/<ghsa id>
//
// the guard asks that repository: GET /repos/{owner}/{repo}/security-advisories/{ghsa_id}
// and requires a non-null published_at (state published, or withdrawn after
// publication), the rule of the sibling listing. The URL only says where to
// ASK; the answer decides. A bare id keeps the older behaviour. These requests
// count against the same per-push bound as the org listing (orgAdvisoryPages),
// run under the same deadline and body cap, and run only after a clean 404 from
// the global database. Every unread answer is a refusal that says WHICH answer
// it was, apart from the "not published" one.

var (
	// ghsaOwnerName: GitHub login rule, alphanumerics and single hyphens inside,
	// at most 39 characters.
	ghsaOwnerName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	// ghsaRepoName: letters, digits, '.', '_' and '-', 1 to 100, never "." or "..".
	ghsaRepoName  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	ghsaStateName = regexp.MustCompile(`^[a-z]{1,16}$`)
)

// publishedAtSet is the one test of publication, for the repository's own
// answer, a cited repository's and the organisation listing alike: published_at
// is set. A withdrawn advisory keeps it (once public, always public); the state
// alone is no evidence, for any state. "Set" is a date-time, as the schemas
// type it (RFC 3339): blanks or any other text are no evidence of a date.
func publishedAtSet(p *string) bool {
	if p == nil {
		return false
	}
	_, err := time.Parse(time.RFC3339, *p)
	return err == nil
}

// namesID is true when a single-advisory answer names the id asked for (GitHub
// ids are case-insensitive). An answer for another id, or for none, is no
// evidence about this one.
func namesID(got, want string) bool { return got != "" && strings.EqualFold(got, want) }

// redactIDs hides what reads as an advisory id, as the refusal hides the cited
// ones: an owner or repository name may be shaped like one.
func redactIDs(s string) string { return ghsaPattern.ReplaceAllString(s, "<id-shaped name>") }

func validOwnerRepo(owner, repo string) bool {
	return ghsaOwnerName.MatchString(owner) && ghsaRepoName.MatchString(repo) && repo != "." && repo != ".."
}

// cite records that a URL names repo ("owner/repo") for id.
func (c *siblingCache) cite(id, repo string) {
	if repo == "" {
		return
	}
	id = strings.ToLower(id)
	if c.cited == nil {
		c.cited = map[string][]string{}
	}
	for _, r := range c.cited[id] {
		if strings.EqualFold(r, repo) {
			return
		}
	}
	c.cited[id] = append(c.cited[id], repo)
}

func (c *siblingCache) note(id, msg string) {
	if c.why == nil {
		c.why = map[string][]string{}
	}
	c.why[id] = append(c.why[id], msg)
}

// citedPublished is true when one repository the text cites for id answers that
// the advisory is published. The pushed repository, already asked, is skipped.
func (c *siblingCache) citedPublished(id string) bool {
	for _, or := range c.cited[strings.ToLower(id)] {
		owner, repo, _ := strings.Cut(or, "/")
		if strings.EqualFold(owner, c.owner) && strings.EqualFold(repo, c.repo) {
			continue
		}
		ok, why := c.lookupRepo(owner, repo, id)
		if ok {
			return true
		}
		c.note(id, why)
	}
	return false
}

// lookupRepo reads one repository's advisory. On false, why names the answer.
func (c *siblingCache) lookupRepo(owner, repo, id string) (bool, string) {
	if !validOwnerRepo(owner, repo) {
		return false, fmt.Sprintf("%q is not a valid GitHub owner/repo name; no request was made", owner+"/"+repo)
	}
	name := "github.com/" + owner + "/" + repo
	if c.pages >= orgAdvisoryPages {
		return false, fmt.Sprintf("the bound of %d requests per push was reached before %s was read; unread", orgAdvisoryPages, name)
	}
	c.pages++
	st, hdr, body, err := ghsaCall("/repos/" + owner + "/" + repo + "/security-advisories/" + id)
	if err != nil {
		switch err.Error() {
		case errTextDeadline:
			return false, fmt.Sprintf("the %s deadline of the push's GitHub work passed before %s was read; unread", ghsaTotal, name)
		case errTextTimeout:
			return false, name + ": the request timed out; unread"
		case errTextTooLarge:
			return false, fmt.Sprintf("%s: the answer exceeded the %d MiB cap; unread", name, ghsaMaxBody>>20)
		}
		return false, name + ": the request failed; unread"
	}
	switch {
	case st == http.StatusTooManyRequests || (st == http.StatusForbidden && (hdr.Get("X-RateLimit-Remaining") == "0" || hdr.Get("Retry-After") != "")):
		return false, fmt.Sprintf("%s: HTTP %d, rate limit; unread", name, st)
	case st == http.StatusUnauthorized || st == http.StatusForbidden:
		return false, fmt.Sprintf("%s: HTTP %d, not authorised to read it; unread", name, st)
	case st == http.StatusNotFound:
		return false, name + ": HTTP 404, no such advisory there or it is not readable; unread"
	case st != http.StatusOK:
		return false, fmt.Sprintf("%s: HTTP %d; unread", name, st)
	}
	var v struct {
		GHSAID      string  `json:"ghsa_id"`
		State       string  `json:"state"`
		PublishedAt *string `json:"published_at"`
	}
	if json.Unmarshal(body, &v) != nil {
		return false, name + ": the answer is not readable JSON; unread"
	}
	if !namesID(v.GHSAID, id) {
		return false, name + ": the answer does not name the advisory asked for; unread"
	}
	if publishedAtSet(v.PublishedAt) {
		return true, ""
	}
	state := "unknown"
	if ghsaStateName.MatchString(v.State) {
		state = v.State
	}
	return false, fmt.Sprintf("%s: the advisory is there but NOT PUBLISHED (state %s)", name, state)
}
