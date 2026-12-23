package reviewgate

import (
	"strings"
	"testing"
)

// The pair of go-filesystems/apfs#87 (comments 7993619245 and 7993695015), with
// the head and the links swapped for the fixtures' own and the long review
// sections cut: what the gate reads is the header lines and the one prose line
// that opens with "**Verdict: APPROVE.**".
const (
	agentAP = "ae5c5875ff72a23ed (claude-opus-5-5)"
	proseAP = "**Verdict: APPROVE.** This commit answers L1, L3 and L4 of my earlier review. L2, `refreshRoot` → `promoteRoot` outside any undo journal, is pre-existing and out of scope. COMPAT.md now documents it as not covered.\n"
	oldAPFS = head + "\nVerdict: APPROVE\nReviewed-by: 1 agent(s), claude-opus-5-5\nReviewer-agent: " + agentAP + "\n\n## Re-review of #87\n\n" + proseAP + "\n### 1. The diff\n\nCI: 8 of 8 checks SUCCESS.\n"
	newAPFS = "Supersedes: " + c1 + "\n" + head + "\nVerdict: APPROVE\nReviewed-by: 1 agent(s), claude-opus-5-5\nReviewer-agent: " + agentAP + "\n\n## Re-review of #87\n\nThis comment replaces the earlier one. The judgement is unchanged.\n"
	oldItem = "issues/comments/101"
)

func oldRun(t *testing.T, cite string, old map[string]any) (Result, error) {
	t.Helper()
	return secRun(t, cite, map[string]map[string]any{oldItem: old})
}

func TestApfs87PairIsSuperseded(t *testing.T) {
	res, err := oldRun(t, newAPFS, review(author, oldAPFS))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(res.Superseded) != 1 || res.Superseded[0] != c1 {
		t.Fatalf("Superseded = %v", res.Superseded)
	}
	if res.Agents != 0 {
		t.Errorf("a superseded comment must not count as an agent verdict: %+v", res)
	}
}

func TestSupersededUnparseableOnAnOlderHead(t *testing.T) {
	older := strings.Replace(oldAPFS, head, old, 1)
	res, err := oldRun(t, newAPFS, review(author, older))
	if err != nil || len(res.Superseded) != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestUnparseableLineStaysRefusedUnlessEveryConditionHolds(t *testing.T) {
	const notOne = "is not one of MERGE, MERGE-OK, SOUND, APPROVE"
	body := func(mid, agent string) string {
		s := head + "\n" + mid
		if agent != "" {
			s += "Reviewer-agent: " + agent + "\n"
		}
		return s + proseAP
	}
	hdr := "Verdict: APPROVE\n"
	for name, c := range map[string]struct {
		cite string
		item map[string]any
		want string
	}{
		"another agent":            {newAPFS, review(author, body(hdr, "a2 (claude-opus-5-5)")), "differs"},
		"same id, a model":         {newAPFS, review(author, body(hdr, "ae5c5875ff72a23ed (other)")), "differs"},
		"no agent":                 {newAPFS, review(author, body(hdr, "")), "identity is missing"},
		"no agent on citing":       {strings.Replace(newAPFS, "Reviewer-agent: "+agentAP+"\n", "", 1), review(author, body(hdr, agentAP)), "identity is missing"},
		"another account":          {newAPFS, review("mallory", body(hdr, agentAP)), "another account"},
		"a BLOCK line":             {newAPFS, review(author, body(hdr+"Verdict: BLOCK\n", agentAP)), "its verdict is BLOCK"},
		"a BLOCK first":            {newAPFS, review(author, body("Verdict: BLOCK\n"+hdr, agentAP)), "its verdict is BLOCK"},
		"BLOCK in the prose line":  {newAPFS, review(author, body(hdr, agentAP)+"Verdict: APPROVE. A BLOCK remains.\n"), notOne},
		"DEFECT on the head":       {newAPFS, review(author, body(hdr+"Verdict: DEFECT\n", agentAP)), "its verdict is DEFECT"},
		"CHANGES on the head":      {newAPFS, review(author, body(hdr+"Verdict: CHANGES\n", agentAP)), notOne},
		"CHANGES word in the line": {newAPFS, review(author, body(hdr, agentAP)+"Verdict: APPROVE. CHANGES asked.\n"), notOne},
		"disagreeing approvals":    {newAPFS, review(author, body(hdr+"Verdict: SOUND\n", agentAP)), "disagree"},
		"no approving line":        {newAPFS, review(author, head+"\nReviewer-agent: "+agentAP+"\n"+proseAP), notOne},
		"names no full sha":        {newAPFS, review(author, strings.Replace(body(hdr, agentAP), head, "no sha", 1)), "no full SHA"},
		"only an abbreviation":     {newAPFS, review(author, strings.Replace(body(hdr, agentAP), head, head[:9], 1)), "abbreviation"},
		"another pull request": {newAPFS, map[string]any{"user": map[string]any{"login": author}, "body": body(hdr, agentAP),
			"state": "COMMENTED", "issue_url": "https://api.github.com/repos/o/r/issues/9"}, notOne},
		"unparseable line in the citing review": {strings.Replace(newAPFS, "Verdict: APPROVE\n", "Verdict: APPROVE\n"+proseAP, 1), review(author, body(hdr, agentAP)), notOne},
	} {
		_, err := oldRun(t, c.cite, c.item)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", name, err, c.want)
		}
	}
}

func TestUnparseableApprovalClassifier(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want bool
	}{
		"apfs":                {oldAPFS, true},
		"two prose lines":     {oldAPFS + proseAP, true},
		"no unparseable":      {"Verdict: APPROVE\n", false},
		"only unparseable":    {proseAP, false},
		"BLOCK":               {"Verdict: APPROVE\nVerdict: BLOCK\n" + proseAP, false},
		"CHANGES":             {"Verdict: APPROVE\nVerdict: CHANGES\n" + proseAP, false},
		"bound CHANGES":       {"Verdict: APPROVE\nVerdict: CHANGES at abc\n" + proseAP, false},
		"approvals differ":    {"Verdict: APPROVE\nVerdict: MERGE\n" + proseAP, false},
		"bound approval":      {"Verdict: APPROVE at " + head + "\n" + proseAP, true},
		"too big":             {strings.Repeat("x", maxVerdictBody+1), false},
		"stale word in prose": {"Verdict: APPROVE\nVerdict: APPROVE, DEFECT fixed\n", false},
	} {
		if got := unparseableApproval(c.body); got != c.want {
			t.Errorf("%s: unparseableApproval = %v, want %v", name, got, c.want)
		}
	}
}
