package main

import (
	"fmt"
	"strings"

	"github.com/go-gitsafe/gitsafe/issuegate"
)

// maxCommitPages bounds the commit listing: GitHub lists at most 250 commits of
// a pull request, 100 per page.
const maxCommitPages = 3

// crossCloseRefusal reads the text GitHub reads for closing keywords -- the
// pull request's title and body and every commit message, which is what a squash
// or merge commit carries to the default branch -- and returns the refusal when
// a closing keyword aims at a repository other than repo, without
// issuegate.CrossMarker on its line. Read-only. "" means nothing found.
//
// ⛔ ON 2026-11-29 a merge closed another repository's unrelated item because a
// COMMIT MESSAGE said "(fix: owner/other#N)" in plain text, as a quotation of an
// earlier incident. The body was clean and the issues gate had read only the
// body. The marker is the one opt-out, for a close that is meant.
func crossCloseRefusal(token, repo string, number int, p *pr) (string, error) {
	type source struct{ where, text string }
	srcs := []source{{"title", p.Title}, {"body", p.Body}}
	for page := 1; page <= maxCommitPages; page++ {
		var commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		url := fmt.Sprintf("%s/repos/%s/pulls/%d/commits?per_page=100&page=%d", apiBase, repo, number, page)
		if err := get(token, url, &commits); err != nil {
			return "", fmt.Errorf("reading the commits: %w", err)
		}
		for _, c := range commits {
			sha := c.SHA
			if len(sha) > 7 {
				sha = sha[:7]
			}
			srcs = append(srcs, source{"commit " + sha, c.Commit.Message})
		}
		if len(commits) < 100 {
			break
		}
	}
	var found []string
	for _, s := range srcs {
		for _, r := range issuegate.CrossRepoCloses(s.text, repo) {
			found = append(found, fmt.Sprintf("%s (%s)", r, s.where))
		}
	}
	if len(found) == 0 {
		return "", nil
	}
	return fmt.Sprintf("a closing keyword aims at another repository than %s and GitHub would close it on merge: %s. "+
		"If it is only a reference write `Refs owner/repo#N` (or `see`) instead, in the text named; "+
		"a commit message cannot be edited by this tool, so reword the commit. "+
		"If the close is meant, add %q on the same line",
		repo, strings.Join(found, ", "), issuegate.CrossMarker), nil
}
