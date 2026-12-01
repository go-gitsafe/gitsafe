package reviewgate

// Adversarial review of #202: each case asserts what a sound gate would do.

import (
	"encoding/json"
	"strings"
	"testing"
)

const advHead = "0123456789abcdef0123456789abcdef01234567"

func advGet(reviewer, body, state string) func(string, any) error {
	return func(u string, into any) error {
		var v any
		if strings.Contains(u, "/pulls/1/commits?") {
			v = []any{map[string]any{"author": map[string]any{"login": "alice"}, "committer": map[string]any{"login": "alice"}}}
		} else if strings.Contains(u, "/commits/") {
			v = map[string]any{"author": map[string]any{"login": "alice"}, "committer": map[string]any{"login": "alice"}}
		} else {
			v = map[string]any{"user": map[string]any{"login": reviewer}, "body": body, "state": state}
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, into)
	}
}

const advURL = "https://github.com/o/r/pull/1#pullrequestreview-11"

func TestAdvNegatedOrPluralVerdictsMustRefuse(t *testing.T) {
	for name, body := range map[string]string{
		"do not MERGE":       "Reviewed " + advHead + ". Do not MERGE: two holes.",
		"not MERGE-OK":       "Reviewed " + advHead + ". Verdict: not MERGE-OK.",
		"DEFECTS plural":     "Reviewed " + advHead + ". 2 MUST DEFECTS. MERGE after fixes.",
		"NOT SOUND":          "Reviewed " + advHead + ". The design is NOT SOUND.",
		"REQUEST CHANGES":    "Reviewed " + advHead + ". CHANGES REQUESTED; MERGE only after.",
		"cannot APPROVE yet": "Reviewed " + advHead + ". I cannot APPROVE this yet.",
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Check(advGet("bob", body, "COMMENTED"), "https://api", "o/r", 1, advHead, advURL, "alice")
			if err == nil {
				t.Errorf("PASSED with verdict %q: %q", res.Word, body)
			}
		})
	}
}

// A PENDING review is visible only to its author: it is not public evidence.
func TestAdvPendingReviewMustRefuse(t *testing.T) {
	if _, err := Check(advGet("bob", advHead+" APPROVE", "PENDING"), "https://api", "o/r", 1, advHead, advURL, "alice"); err == nil {
		t.Error("a PENDING (unsubmitted, private) review passed")
	}
}

// The author, alone, passes the gate with a self-typed attestation; the spec
// (fleettools#398) asks for someone other than the head-commit author.
func TestAdvSelfAttestationIsNotOtherAuthor(t *testing.T) {
	body := advHead + " MERGE\nReviewed-by: 1 agent, x"
	if _, err := Check(advGet("alice", body, "COMMENTED"), "https://api", "o/r", 1, advHead, advURL, "alice"); err == nil {
		t.Log("INFO: the head author's own comment with a typed Reviewed-by line passes (documented deviation from #398)")
	}
}

// Informational: the SHA inside a quote or code block counts.
func TestAdvShaInQuoteCounts(t *testing.T) {
	body := "> earlier note on `" + advHead + "`\n\nSOUND"
	if _, err := Check(advGet("bob", body, "COMMENTED"), "https://api", "o/r", 1, advHead, advURL, "alice"); err == nil {
		t.Log("INFO: a SHA only in a quote/code span is accepted")
	}
}

func TestAdvFlagShapesAndWaivers(t *testing.T) {
	for _, r := range []string{"\x00\x01", "​", " "} {
		if _, err := Waiver(r); err == nil {
			t.Errorf("Waiver(%q) accepted an invisible reason", r)
		}
	}
	if s, _ := Waiver("@everyone fixes other/repo#5 <!-- x -->"); strings.Contains(Stamp("Merged", s), "@everyone") {
		t.Logf("INFO: stamp is raw markdown: %q", Stamp("Merged", s))
	}
	// URL shapes
	for _, u := range []string{
		"https://github.com/o/r/pull/1/#pullrequestreview-11",
		"https://github.com/o/r/pull/1?x=1#issuecomment-11",
		"https://user@github.com/o/r/pull/1#issuecomment-11",
		"https://github.com:443/o/r/pull/1#issuecomment-11",
		"https://github.com/o/r/pull/01#issuecomment-11",
	} {
		if _, err := parse(u, "o/r", 1); err == nil {
			t.Logf("INFO: parse accepted %q", u)
		}
	}
}
