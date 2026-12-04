package main

// judgeGHSA refuses a push to a PUBLIC GitHub repository whose new commits
// mention a GitHub Security Advisory id the advisory does not yet publish.
//
// The incident it answers: a message file shared between parallel sessions
// carried the commit message of a fix prepared in a private advisory fork into
// a public push. The id of an unpublished advisory is an embargoed fact.
//
// Sources opened before writing it:
//   - github/advisory-database README: the id is GHSA-xxxx-xxxx-xxxx, each x
//     one of 23456789cfghjmpqrvwx, all lowercase.
//   - GitHub REST "Repository security advisories": GET
//     /repos/{o}/{r}/security-advisories/{ghsa_id} answers 200, 403 or 404; the
//     body has `state` (published, closed, withdrawn, draft, triage) and a
//     nullable `published_at`; an unpublished advisory is readable only by a
//     security manager, an administrator or a collaborator of the advisory.
//     The page does not say whether a draft the caller cannot read is a 403 or
//     a 404, so BOTH, like any other failure, are read as "not published".
//   - GitHub REST "Global security advisories": GET /advisories/{ghsa_id}
//     answers 200 or 404.
//
// Fail-closed, on purpose. The API is called only when an id is present, so a
// push without one never depends on the network. When one is present, a
// visibility that cannot be read, or an advisory that cannot be read, REFUSES:
// a draft looks exactly like a 404, and the cost of a false refusal is one
// environment variable, while the cost of a false pass is a disclosure that
// cannot be taken back. Private repositories (temporary advisory forks
// included) are allowed: that is where the text is meant to live.
//
// The refusal names the commit and the line, never the id: printing it would
// put the embargoed fact in a transcript.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/go-gitsafe/gitsafe/protect"
)

// ghsaEscape lets one push through on purpose.
const ghsaEscape = "GITSAFE_ALLOW_GHSA"

var ghsaPattern = regexp.MustCompile(`(?i)GHSA-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}`)

// ghsaAPI answers a GET of an api.github.com path. A var so the tests use a
// fake; the real one reads the token FILE, never an environment variable.
var ghsaAPI = realGHSAAPI

var (
	ghsaBase      = "https://api.github.com"
	ghsaTokenPath = ghauth.DefaultPath
)

func realGHSAAPI(path string) (int, []byte, error) {
	tok, err := ghauth.Read(ghsaTokenPath())
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodGet, ghsaBase+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	c := &http.Client{Timeout: 15 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

// githubRepo returns owner and repo of a github.com remote URL (https, ssh://
// or scp-like), and false for anything else.
func githubRepo(raw string) (string, string, bool) {
	var path string
	switch {
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
			return "", "", false
		}
		path = u.Path
	default:
		host, p, _ := strings.Cut(raw, ":") // no colon: p is empty and fails below
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		if !strings.EqualFold(host, "github.com") {
			return "", "", false
		}
		path = p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, repo, ok := strings.Cut(path, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

// ghsaHit is one place an id appears; the id itself is kept for the lookup and
// never printed.
type ghsaHit struct {
	sha, where, id string
}

// ghsaIn returns the ids in text, with the 1-based line each is on.
func ghsaIn(text string) (lines []int, ids []string) {
	for i, l := range strings.Split(text, "\n") {
		for _, m := range ghsaPattern.FindAllString(l, -1) {
			lines = append(lines, i+1)
			ids = append(ids, strings.ToLower(m))
		}
	}
	return lines, ids
}

// addedLines keeps the lines a diff ADDS, remembering each one's line number in
// the diff text.
func addedLines(diff string) string {
	var b strings.Builder
	for _, l := range strings.Split(diff, "\n") {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			b.WriteString(l[1:])
		}
		b.WriteString("\n")
	}
	return b.String()
}

func judgeGHSA(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv(ghsaEscape) != "" || len(args) < 2 {
		return 0
	}
	owner, repo, ok := githubRepo(args[1])
	if !ok {
		return 0
	}
	remote := "origin"
	if args[0] != "" {
		remote = args[0]
	}
	var hits []ghsaHit
	seenCommit := map[string]bool{}
	for _, u := range protect.Parse(bytes.NewReader(refs)) {
		if u.Deleting() {
			continue
		}
		revArgs := []string{"rev-list", u.LocalSHA, "--not", "--remotes=" + remote}
		if !u.Creating() {
			revArgs = append(revArgs, u.RemoteSHA)
		}
		out, err := gitOutput(revArgs...)
		if err != nil {
			continue // git cannot say: the other judges and the server still stand
		}
		for _, sha := range strings.Fields(out) {
			if seenCommit[sha] {
				continue
			}
			seenCommit[sha] = true
			if msg, err := gitOutput("show", "-s", "--format=%B", sha); err == nil {
				ls, ids := ghsaIn(msg)
				for i := range ids {
					hits = append(hits, ghsaHit{sha, fmt.Sprintf("message line %d", ls[i]), ids[i]})
				}
			}
			if diff, err := gitOutput("diff-tree", "--root", "-m", "-p", "-U0", "--no-commit-id", sha); err == nil {
				ls, ids := ghsaIn(addedLines(diff))
				for i := range ids {
					hits = append(hits, ghsaHit{sha, fmt.Sprintf("diff line %d", ls[i]), ids[i]})
				}
			}
		}
	}
	if len(hits) == 0 {
		return 0 // no id, no API call
	}
	private, err := repoIsPrivate(owner, repo)
	if err == nil && private {
		return 0
	}
	var bad []ghsaHit
	reason := ""
	if err != nil {
		reason = "the repository's visibility could not be read, so it is treated as public"
		bad = hits
	} else {
		known := map[string]bool{}
		for _, h := range hits {
			pub, seen := known[h.id]
			if !seen {
				pub = advisoryPublished(owner, repo, h.id)
				known[h.id] = pub
			}
			if !pub {
				bad = append(bad, h)
			}
		}
		reason = "each advisory below does not read as published"
	}
	if len(bad) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — %d place(s) name a security advisory id, and %s.\n\n", len(bad), reason)
	for _, h := range bad {
		fmt.Fprintf(stderr, "      commit %s, %s\n", h.sha, h.where)
	}
	fmt.Fprintf(stderr, "\n  The id of an unpublished advisory is embargoed. A draft looks like a 404\n")
	fmt.Fprintf(stderr, "  to this check, so an unreadable advisory is refused too. The id is not\n")
	fmt.Fprintf(stderr, "  printed here on purpose. Reword the commit, or publish the advisory first.\n\n")
	fmt.Fprintf(stderr, "  If this really is meant:\n")
	fmt.Fprintf(stderr, "      %s=1 gitpush %s ...\n\n", ghsaEscape, remote)
	return 1
}

func repoIsPrivate(owner, repo string) (bool, error) {
	st, body, err := ghsaAPI("/repos/" + owner + "/" + repo)
	if err != nil || st != http.StatusOK {
		return false, fmt.Errorf("status %d", st)
	}
	var v struct {
		Private    *bool  `json:"private"`
		Visibility string `json:"visibility"`
	}
	if json.Unmarshal(body, &v) != nil || (v.Private == nil && v.Visibility == "") {
		return false, fmt.Errorf("unreadable")
	}
	if v.Visibility == "private" || v.Visibility == "internal" {
		return true, nil
	}
	return v.Private != nil && *v.Private, nil
}

// advisoryPublished is true only on positive evidence: the repository's own
// advisory is published, or the global database holds the id. Anything else,
// a 403 and a 404 included, is "not published".
func advisoryPublished(owner, repo, id string) bool {
	if st, body, err := ghsaAPI("/repos/" + owner + "/" + repo + "/security-advisories/" + id); err == nil && st == http.StatusOK {
		var v struct {
			State       string  `json:"state"`
			PublishedAt *string `json:"published_at"`
		}
		if json.Unmarshal(body, &v) == nil && (v.State == "published" || (v.PublishedAt != nil && *v.PublishedAt != "")) {
			return true
		}
	}
	st, _, err := ghsaAPI("/advisories/" + id)
	return err == nil && st == http.StatusOK
}
