// Package branchdelete knows when a git push deletes a remote branch, and what
// to say about it.
//
// Nothing deletes a remote branch by hand safely: the default branch, a
// protected one, one with an open pull request and one whose work landed
// nowhere all look alike to `git push --delete`. ghbranch (go-fleettools)
// checks every branch before it deletes any, over the API, so a push that
// deletes one is refused and ghbranch is named. ghbranch never pushes, so the
// refusal never stands in its way.
package branchdelete

import "strings"

// Escape lets one command delete a branch by push on purpose.
const Escape = "GITSAFE_ALLOW_BRANCH_DELETE"

// Advice is what to run instead.
const Advice = "ghbranch checks every branch before it deletes any (not the default branch, not\n" +
	"protected, no open pull request, its work landed) and reads each deletion back:\n\n" +
	"    ghbranch owner/repo delete topic-a topic-b\n" +
	"    ghbranch owner/repo delete topic-a --dry-run"

// Spells reports whether the arguments of a `git push` (after the word push)
// ask to delete a remote ref: --delete, a short cluster holding d (-d, -fd),
// or a refspec with an empty source (:topic, +:topic). --mirror and --prune
// can delete too, and are judged by the pre-push hook from the refs git sends.
func Spells(args []string) bool {
	for _, a := range args {
		switch {
		case a == "--delete":
			return true
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") && len(a) > 1 && !strings.Contains(a, "=") && strings.Contains(a[1:], "d"):
			return true
		case strings.HasPrefix(a, ":") || strings.HasPrefix(a, "+:"):
			return true
		}
	}
	return false
}

// Branch reports whether a ref a push updates is a branch.
func Branch(ref string) bool { return strings.HasPrefix(ref, "refs/heads/") }
