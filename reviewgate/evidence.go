package reviewgate

import "strings"

// The parsing rules of this package, one rule per function, for a gate that
// reads reviews of something other than a pull-request head (git-pre-push-guard
// reads the reviews of a commit about to be pushed). They are the very rules
// ghmerge applies, so the two cannot disagree about what a review says.

// ApprovingVerdict returns the approving word of body's `Verdict:` line bound,
// when it is bound at all, to the full SHA sha; it errs when there is no
// Verdict line, when a line is not MERGE, MERGE-OK, SOUND or APPROVE, or when
// the lines disagree or bind another SHA.
func ApprovingVerdict(body, sha string) (string, error) { return verdict(body, sha) }

// RefusingVerdict says body holds at least one `Verdict:` line of the reviewer's
// own whose word is not an approving one (DEFECT, BLOCK, CHANGES, anything
// else), whatever its SHA binding.
func RefusingVerdict(body string) bool {
	for _, raw := range verdictRests(body) {
		if word, _ := splitVerdict(raw); !approving[word] {
			return true
		}
	}
	return false
}

// NamesSHA errs unless body holds the full SHA sha as a whole hex run; an
// abbreviation is refused and said to be one.
func NamesSHA(body, full string) error { return sha(body, full) }

// Attests says body holds a `Reviewed-by: <N> agent(s), <model(s)>` line.
func Attests(body string) bool { return attestation.MatchString(body) }

// Uncommented is body without its HTML comments, which a reader does not see;
// an unclosed one hides the rest.
func Uncommented(body string) string {
	body = htmlComment.ReplaceAllString(body, "")
	if i := strings.Index(body, "<!--"); i >= 0 {
		body = body[:i]
	}
	return body
}
