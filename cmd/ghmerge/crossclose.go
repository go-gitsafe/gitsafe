package main

import (
	"fmt"
	"strings"

	"github.com/go-gitsafe/gitsafe/issuegate"
)

// crossCloseRefusal judges the text GitHub reads for closing keywords -- the
// pull request's title and body and every commit message, which is what a squash
// or merge commit carries to the default branch (see prTexts) -- and returns
// the refusal when a closing keyword aims at a repository other than repo,
// without issuegate.CrossMarker on its line. Pure. "" means nothing found.
//
// ⛔ ON 2026-11-29 a merge closed another repository's unrelated item because a
// COMMIT MESSAGE said "(fix: owner/other#N)" in plain text, as a quotation of an
// earlier incident. The body was clean and the issues gate had read only the
// body. The marker is the one opt-out, for a close that is meant.
func crossCloseRefusal(repo string, srcs []issuegate.Source) string {
	var found []string
	for _, s := range srcs {
		for _, r := range issuegate.CrossRepoCloses(s.Text, repo) {
			found = append(found, fmt.Sprintf("%s (%s)", r, s.Where))
		}
	}
	if len(found) == 0 {
		return ""
	}
	return fmt.Sprintf("a closing keyword aims at another repository than %s and GitHub would close it on merge: %s. "+
		"If it is only a reference write `Refs owner/repo#N` (or `see`) instead, in the text named; "+
		"a commit message cannot be edited by this tool, so reword the commit. "+
		"If the close is meant, add %q on the same line",
		repo, strings.Join(found, ", "), issuegate.CrossMarker)
}
