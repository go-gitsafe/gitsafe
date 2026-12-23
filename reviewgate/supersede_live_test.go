package reviewgate

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The live pair of go-filesystems/apfs#87, whole: the two API responses and the
// pull request's commit list are testdata files fetched with `ghget`, unedited.
// Only the link in the newer body is pointed at the fake's comment 101, which the
// fake server needs to route it.
func liveAPFS(t *testing.T) (oldBody, newBody string, rawCommits []byte) {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	body := func(name string) string {
		var c struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal(read(name), &c); err != nil {
			t.Fatal(err)
		}
		return c.Body
	}
	oldBody = body("apfs87-comment-7993619245.json")
	newBody = strings.Replace(body("apfs87-comment-7993695015.json"),
		"https://github.com/go-filesystems/apfs/pull/87#issuecomment-7993619245", c1, 1)
	return oldBody, newBody, read("apfs87-pull-commits.json")
}

const apfsHead = "abc9d2b8bffc0c778e39dd269073770bc5f66fb1"

func liveRun(t *testing.T, oldBody, newBody string, commits []byte) (Result, error) {
	t.Helper()
	f := newFake(map[string]map[string]any{
		"issues/comments/100": review("tannevaled", newBody),
		oldItem:               review("tannevaled", oldBody),
	})
	f.rawCommits = commits
	api := f.serve(t)
	return Check(getter(t), api, repo, 7, apfsHead, sum, "opener")
}

func TestLiveApfs87PairIsSuperseded(t *testing.T) {
	oldBody, newBody, commits := liveAPFS(t)
	// The old body names the full head AND the abbreviation abc9d2b.
	if !strings.Contains(oldBody, apfsHead) || !strings.Contains(oldBody, "at abc9d2b ") {
		t.Fatal("fixture lost the head or the abbreviation")
	}
	res, err := liveRun(t, oldBody, newBody, commits)
	if err != nil {
		t.Fatalf("the live pair refuses: %v", err)
	}
	if len(res.Superseded) != 1 || res.Superseded[0] != c1 {
		t.Fatalf("Superseded = %v", res.Superseded)
	}
}

func TestLiveApfs87AbbreviationAloneStillRefuses(t *testing.T) {
	oldBody, newBody, commits := liveAPFS(t)
	oldBody = strings.ReplaceAll(oldBody, apfsHead, "abc9d2b")
	if _, err := liveRun(t, oldBody, newBody, commits); err == nil || !strings.Contains(err.Error(), "no full SHA") {
		t.Fatalf("err = %v", err)
	}
}

// A conditional approval is not an approval (gitsafe#248, second review), and an
// unparseable line may only restate a clean one.
func TestConditionalOrUnbackedApprovalRefuses(t *testing.T) {
	const clean = "Verdict: APPROVE\n"
	hdr := head + "\nReviewer-agent: " + agentAP + "\n"
	for name, body := range map[string]string{
		"MERGE after X":            hdr + "Verdict: MERGE\nVerdict: MERGE after the L2 fix lands\n",
		"APPROVE if CI passes":     hdr + clean + "Verdict: APPROVE if CI passes\n",
		"APPROVE, but":             hdr + clean + "Verdict: APPROVE, but L2 is open\n",
		"APPROVE colon":            hdr + clean + "Verdict: APPROVE: after the fix\n",
		"no clean line":            hdr + "Verdict: APPROVE. All good.\n",
		"clean line of another":    hdr + "Verdict: SOUND\nVerdict: APPROVE. All good.\n",
		"two unparseable words":    hdr + clean + "Verdict: APPROVE. Fine.\nVerdict: MERGE. Fine.\n",
		"clean words differ":       hdr + clean + "Verdict: MERGE\nVerdict: MERGE. Fine.\n",
		"stray third line":         hdr + clean + "Verdict: APPROVE. Fine.\nVerdict: LGTM maybe\n",
		"never merge as is":        hdr + clean + "Verdict: APPROVE. Never merge this as is.\n",
		"do not merge yet":         hdr + clean + "Verdict: APPROVE. Do not merge yet.\n",
		"hold until CI":            hdr + clean + "Verdict: APPROVE. Hold until CI.\n",
		"later sentence hedge":     hdr + clean + "Verdict: APPROVE. Fine. Wait for the L2 fix.\n",
		"probe not ready to merge": hdr + clean + "Verdict: APPROVE. Looks fine. Not ready to merge.\n",
		"probe no merge yet":       hdr + clean + "Verdict: APPROVE. Looks fine. No merge yet.\n",
		"probe do not land":        hdr + clean + "Verdict: APPROVE. Looks fine. Do not land it.\n",
		"probe not mergeable":      hdr + clean + "Verdict: APPROVE. Looks fine. Not mergeable as is.\n",
		"probe premature":          hdr + clean + "Verdict: APPROVE. Looks fine. Merging now would be premature.\n",
		"probe conditional":        hdr + clean + "Verdict: APPROVE. Looks fine. Conditional on L2.\n",
		"probe semicolon":          hdr + clean + "Verdict: APPROVE. Fine; not ready to merge.\n",
		"probe comma":              hdr + clean + "Verdict: APPROVE. Fine, not ready.\n",
		"probe retracted":          hdr + clean + "Verdict: APPROVE. Fine. Retracted.\n",
		"probe wait":               hdr + clean + "Verdict: APPROVE. Fine. Wait for L2.\n",
		"probe do NOT merge":       hdr + clean + "Verdict: APPROVE. Fine. Do NOT merge.\n",
		"probe no space":           hdr + clean + "Verdict: APPROVE.Not ready.\n",
		"probe version dot":        hdr + clean + "Verdict: APPROVE. v1.2 not ready.\n",
		"probe curly dont":         hdr + clean + "Verdict: APPROVE. Fine. We don’t ship this.\n",
		"cannot merge":             hdr + clean + "Verdict: APPROVE. Fine. Cannot merge.\n",
		"can not ship":             hdr + clean + "Verdict: APPROVE. Fine. We can not ship it.\n",
		"not yet":                  hdr + clean + "Verdict: APPROVE. Not yet.\n",
		"no":                       hdr + clean + "Verdict: APPROVE. No.\n",
		"never":                    hdr + clean + "Verdict: APPROVE. Fine. Never.\n",
		"needs another pass":       hdr + clean + "Verdict: APPROVE. Needs another pass.\n",
		"stray line first":         hdr + clean + "Verdict: LGTM maybe\nVerdict: APPROVE. Fine.\n",
		"unparsed words differ":    hdr + "Verdict: MERGE\nVerdict: APPROVE. Fine.\nVerdict: MERGE. Fine.\n",
	} {
		if unparseableApproval(body) {
			t.Errorf("%s: classified as skippable", name)
		}
		if _, err := oldRun(t, newAPFS, review(author, body)); err == nil {
			t.Errorf("%s: merged", name)
		}
	}
	// What stays skippable: sentence-ending punctuation or the end of the line,
	// beside a clean line with the same word, emphasis stripped.
	for name, line := range map[string]string{
		"period":      "**Verdict: APPROVE.** Fine.\n",
		"bang":        "Verdict: APPROVE! Fine.\n",
		"description": "Verdict: APPROVE. This commit answers L1. COMPAT.md now documents it as not covered.\n",
		"version":     "Verdict: APPROVE. Fine on v1.2, no regressions.\n",
	} {
		if !unparseableApproval(hdr + clean + line) {
			t.Errorf("%s: refused", name)
		}
	}
}
