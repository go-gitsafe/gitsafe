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

// The reviewer's probe values (gitsafe#248): every one was skipped by the deny-list
// and must refuse under the allow-list.
func TestEveryNonApprovingVerdictValueRefuses(t *testing.T) {
	for _, v := range []string{
		"block", "Defect, fix first", "2 DEFECTS remain", "CHANGES_REQUESTED", "REQUESTCHANGES",
		"REJECT", "DO NOT MERGE", "\u0412LOCK", "BLO\u200bCK", "do not merge, block on L2", "APPROVED",
		"MERGE-NOT", "approve. lower case", "",
	} {
		body := oldAPFS + "Verdict: " + v + "\n"
		if unparseableApproval(body) {
			t.Errorf("value %q: classified as skippable", v)
		}
		_, err := oldRun(t, newAPFS, review(author, body))
		if err == nil {
			t.Errorf("value %q: merged", v)
		}
	}
}

func TestRefusalWordAnywhereInTheBodyRefuses(t *testing.T) {
	for name, extra := range map[string]string{
		"upper":       "BLOCK: L2 is unfixed.\n",
		"lower":       "this is a defect.\n",
		"plural":      "2 DEFECTS remain.\n",
		"changes":     "CHANGES are needed.\n",
		"reject":      "I reject this.\n",
		"cyrillic":    "\u0412LOCK on L2.\n",
		"zero width":  "BLO\u200bCK on L2.\n",
		"full width":  "\uFF22\uFF2C\uFF2F\uFF23\uFF2B on L2.\n",
		"do not":      "Do not merge yet.\n",
		"dont":        "Don't merge yet.\n",
		"in comment":  "<!-- BLOCK -->\n",
		"inside code": "```\nDEFECT\n```\n",
	} {
		if unparseableApproval(oldAPFS + extra) {
			t.Errorf("%s: classified as skippable", name)
		}
		if _, err := oldRun(t, newAPFS, review(author, oldAPFS+extra)); err == nil {
			t.Errorf("%s: merged", name)
		}
	}
	// Prose that merely contains the letters is not a refusal word.
	if !unparseableApproval(oldAPFS + "One nit, not blocking. A refusal can leave blocks already freed; no code change.\n") {
		t.Error("whole-word scan refused harmless prose")
	}
}

func TestBindingMustBeACommitOfThePullRequest(t *testing.T) {
	const random = "abababababababababababababababababababab"
	const otherBranch = "dddddddddddddddddddddddddddddddddddddddd"
	for name, sha := range map[string]string{"random 40-hex": random, "sha of another branch": otherBranch} {
		unparsed := strings.Replace(oldAPFS, head, sha, 1)
		if _, err := oldRun(t, newAPFS, review(author, unparsed)); err == nil || !strings.Contains(err.Error(), "no full SHA that is the head or a commit of this pull request") {
			t.Errorf("unparseable, %s: err = %v", name, err)
		}
		// The #215/#220 path is tightened the same way.
		_, err := secRun(t, citing("a1 (m)"), map[string]map[string]any{"issues/comments/101": defectOn(sha, "a1 (m)")})
		if err == nil || !strings.Contains(err.Error(), "its verdict is DEFECT") {
			t.Errorf("DEFECT, %s: err = %v", name, err)
		}
	}
}

func TestUnreadCommitsRefuseTheSupersede(t *testing.T) {
	f := newFake(map[string]map[string]any{
		"issues/comments/100": review(author, newAPFS),
		oldItem:               review(author, oldAPFS),
	})
	f.commitsStatus = 500
	if _, err := run(t, f, sum); err == nil || !strings.Contains(err.Error(), "UNREAD") && !strings.Contains(err.Error(), "commits") {
		t.Fatalf("err = %v", err)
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
