package reviewgate

import (
	"strings"
	"testing"
)

// old is a full SHA that is not the head (synthetic).
const old = "8eae717c15a1cb23589122934394f508f8f6100d"

func citing(agent string) string {
	s := "Re-review of " + head + ", supersedes " + c1 + "\n"
	if agent != "" {
		s += "Reviewer-agent: " + agent + "\n"
	}
	return s + "Reviewed-by: 1 agent, claude-opus-5-5\nVerdict: MERGE-OK\n"
}

func defectOn(sha, agent string) map[string]any {
	return review(author, agentBody(sha, "DEFECT", agent))
}

func TestStaleDefectIsSupersededByTheSameAgentOnTheHead(t *testing.T) {
	res, err := secRun(t, citing("a1 (m)"), map[string]map[string]any{"issues/comments/101": defectOn(old, "a1 (m)")})
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(res.Superseded) != 1 || res.Superseded[0] != c1 {
		t.Fatalf("Superseded = %v", res.Superseded)
	}
	if !strings.Contains(res.String(), c1) || !strings.Contains(StampUnverified("Merged", res), c1) {
		t.Errorf("the superseded comment is not named:\n%s\n%s", res, StampUnverified("Merged", res))
	}
}

func TestSupersessionStaysRefusedUnlessEveryConditionHolds(t *testing.T) {
	for name, c := range map[string]struct {
		cite string
		dfct map[string]any
		want string
	}{
		"defect on the current head":        {citing("a1 (m)"), defectOn(head, "a1 (m)"), "its verdict is DEFECT"},
		"defect names old and current head": {citing("a1 (m)"), review(author, "old "+old+" now "+head+"\nReviewer-agent: a1 (m)\nVerdict: DEFECT\n"), "its verdict is DEFECT"},
		"defect names an abbreviation":      {citing("a1 (m)"), review(author, "old "+old+" now "+head[:9]+"\nReviewer-agent: a1 (m)\nVerdict: DEFECT\n"), "its verdict is DEFECT"},
		"defect with no sha":                {citing("a1 (m)"), review(author, "Reviewer-agent: a1 (m)\nVerdict: DEFECT\n"), "its verdict is DEFECT"},
		"defect with only a short sha":      {citing("a1 (m)"), review(author, old[:12]+"\nReviewer-agent: a1 (m)\nVerdict: DEFECT\n"), "its verdict is DEFECT"},
		"no agent on the defect":            {citing("a1 (m)"), defectOn(old, ""), "identity is missing"},
		"no agent on the citing review":     {citing(""), defectOn(old, "a1 (m)"), "identity is missing"},
		"model line only on both":           {citing(""), review(author, "old "+old+"\nReviewed-by: 1 agent, claude-opus-5-5\nVerdict: DEFECT\n"), "identity is missing"},
		"another agent":                     {citing("a1 (m)"), defectOn(old, "a2 (m)"), "differs"},
		"same id, another model":            {citing("a1 (m)"), defectOn(old, "a1 (n)"), "differs"},
		"another account":                   {citing("a1 (m)"), review("mallory", agentBody(old, "DEFECT", "a1 (m)")), "another account"},
		"a BLOCK is never superseded":       {citing("a1 (m)"), review(author, agentBody(old, "BLOCK", "a1 (m)")), "its verdict is BLOCK"},
		"a DEFECT then a BLOCK":             {citing("a1 (m)"), review(author, agentBody(old, "DEFECT", "a1 (m)")+"Verdict: BLOCK\n"), "its verdict is DEFECT"},
		"comment of another pull request": {citing("a1 (m)"), map[string]any{"user": map[string]any{"login": author}, "body": agentBody(old, "DEFECT", "a1 (m)"),
			"state": "COMMENTED", "issue_url": "https://api.github.com/repos/o/r/issues/9"}, "its verdict is DEFECT"},
	} {
		_, err := secRun(t, c.cite, map[string]map[string]any{"issues/comments/101": c.dfct})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", name, err, c.want)
		}
	}
}

// CHANGES gets the same rule as DEFECT (go-macos/go-macos.github.io#37).
func changesOn(sha, agent string) map[string]any {
	return review(author, agentBody(sha, "CHANGES", agent))
}

func TestStaleChangesIsSupersededByTheSameAgentOnTheHead(t *testing.T) {
	res, err := secRun(t, citing("a1 (m)"), map[string]map[string]any{"issues/comments/101": changesOn(old, "a1 (m)")})
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(res.Superseded) != 1 || res.Superseded[0] != c1 {
		t.Fatalf("Superseded = %v", res.Superseded)
	}
}

func TestChangesStaysRefusedUnlessEveryConditionHolds(t *testing.T) {
	const notOne = `"Verdict:CHANGES" is not one of`
	for name, c := range map[string]struct {
		dfct map[string]any
		want string
	}{
		"changes on the current head":      {changesOn(head, "a1 (m)"), notOne},
		"changes bound to a prefix sha":    {review(author, "old "+old+" now "+head[:9]+"\nReviewer-agent: a1 (m)\nVerdict: CHANGES\n"), notOne},
		"changes with only a short sha":    {review(author, old[:12]+"\nReviewer-agent: a1 (m)\nVerdict: CHANGES\n"), notOne},
		"changes of another agent":         {changesOn(old, "a2 (m)"), "differs"},
		"changes with no agent":            {changesOn(old, ""), "identity is missing"},
		"changes of another account":       {review("mallory", agentBody(old, "CHANGES", "a1 (m)")), "another account"},
		"changes then a BLOCK":             {review(author, agentBody(old, "CHANGES", "a1 (m)")+"Verdict: BLOCK\n"), notOne},
		"a BLOCK superseded is refused":    {review(author, agentBody(old, "BLOCK", "a1 (m)")), "its verdict is BLOCK"},
		"changes beside an approving line": {review(author, agentBody(old, "CHANGES", "a1 (m)")+"Verdict: MERGE-OK\n"), notOne},
		"changes from another PR": {map[string]any{"user": map[string]any{"login": author}, "body": agentBody(old, "CHANGES", "a1 (m)"),
			"state": "COMMENTED", "issue_url": "https://api.github.com/repos/o/r/issues/9"}, notOne},
	} {
		_, err := secRun(t, citing("a1 (m)"), map[string]map[string]any{"issues/comments/101": c.dfct})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", name, err, c.want)
		}
	}
}

// The shape of a real refusal: both verdicts carry only a model line.
func TestModelOnlyShapeStaysRefused(t *testing.T) {
	cite := "Re " + head + " links " + c1 + "\nReviewed-by: 1 agent, claude-opus-5-5\nVerdict: MERGE-OK\n"
	dfct := review(author, "bound to "+old+"\nReviewed-by: 1 agent, claude-opus-5-5\nVerdict: DEFECT\n")
	if _, err := secRun(t, cite, map[string]map[string]any{"issues/comments/101": dfct}); err == nil {
		t.Fatal("merged")
	}
}

func TestSupersededDefectWithAnotherLiveDefectStillRefuses(t *testing.T) {
	cite := citing("a1 (m)") + "also " + c2 + "\n"
	_, err := secRun(t, cite, map[string]map[string]any{
		"issues/comments/101": defectOn(old, "a1 (m)"),
		"issues/comments/102": defectOn(head, "a1 (m)"),
	})
	if err == nil || !strings.Contains(err.Error(), c2) {
		t.Fatalf("err = %v", err)
	}
}
