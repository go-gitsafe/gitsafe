package main

// The review gate (go-fleettools/fleettools#398): the unit rules are in package
// reviewgate; these tests are about what ghmerge does with them, against a fake
// GitHub that records every write.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	reviewHead = "0123456789abcdef0123456789abcdef01234567"
	reviewRepo = "go-gitsafe/gitsafe"
	reviewURL  = "https://github.com/go-gitsafe/gitsafe/pull/1#pullrequestreview-11"
)

type reviewFake struct {
	reviewer, body string
	opener         string // who opened the pull request ("": dave)
	noOpener       bool   // the answer has no user
	reviewStatus   int    // 0: 200
	stampStatus    int    // 0: 201
	mergeStatus    int    // 0: 200
	requests       []string
	comments       []string
	merged         bool
	alreadyMerged  bool              // the pull request is merged before ghmerge looks
	mergeBody      string            // the body of the merge request
	agents         map[string]string // issue comment id -> body of a per-agent verdict
}

func (f *reviewFake) serve(t *testing.T) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		p := strings.TrimPrefix(r.URL.Path, "/repos/"+reviewRepo)
		switch {
		case isStackedList(r):
			fmt.Fprint(w, "[]")
		case r.Method == http.MethodPost && p == "/issues/1/comments":
			b, _ := io.ReadAll(r.Body)
			f.comments = append(f.comments, string(b))
			if f.stampStatus != 0 {
				w.WriteHeader(f.stampStatus)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{}`)
		case p == "/pulls/1":
			pr := green()
			pr["head"].(map[string]any)["sha"] = reviewHead
			opener := f.opener
			if opener == "" {
				opener = "dave"
			}
			if !f.noOpener {
				pr["user"] = map[string]any{"login": opener}
			}
			if f.alreadyMerged {
				pr["merged"] = true
			}
			_ = json.NewEncoder(w).Encode(pr)
		case p == "/commits/"+reviewHead:
			fmt.Fprint(w, `{"author":{"login":"alice"},"committer":{"login":"alice"}}`)
		case p == "/pulls/1/commits":
			fmt.Fprint(w, `[{"author":{"login":"alice"},"committer":{"login":"alice"}}]`)
		case p == "/pulls/1/reviews/11":
			if f.reviewStatus != 0 {
				w.WriteHeader(f.reviewStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user": map[string]any{"login": f.reviewer}, "body": f.body, "state": "COMMENTED"})
		case strings.HasPrefix(p, "/issues/comments/") && f.agents[strings.TrimPrefix(p, "/issues/comments/")] != "":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issue_url": "https://api.github.com/repos/" + reviewRepo + "/issues/1",
				"user":      map[string]any{"login": "alice"}, "body": f.agents[strings.TrimPrefix(p, "/issues/comments/")]})
		case strings.HasSuffix(p, "/commits"):
			fmt.Fprint(w, `[{"commit":{"message":"a commit"}}]`)
		case strings.HasSuffix(p, "/merge"):
			b, _ := io.ReadAll(r.Body)
			f.mergeBody = string(b)
			if f.mergeStatus != 0 {
				w.WriteHeader(f.mergeStatus)
				fmt.Fprint(w, `{"message":"no"}`)
				return
			}
			f.merged = true
			fmt.Fprint(w, `{"merged":true}`)
		case strings.Contains(p, "/check-runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"check_runs": []map[string]any{green2()}})
		case strings.HasSuffix(p, "/status"):
			fmt.Fprint(w, `{"statuses":[]}`)
		case strings.Contains(p, "/git/refs/heads/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("the fake GitHub was asked for %s %q", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	was := apiBase
	apiBase = s.URL
	t.Cleanup(func() { apiBase = was })
}

// green2 is one passing check run.
func green2() map[string]any {
	return map[string]any{"id": 1, "name": "test", "status": "completed", "conclusion": "success",
		"started_at": "2026-12-01T10:00:00Z"}
}

func reviewRun(t *testing.T, f *reviewFake, args ...string) (int, string, string) {
	t.Helper()
	f.serve(t)
	var out, errb bytes.Buffer
	code := run(append([]string{"-token-file", withToken(t)}, append(args, reviewRepo, "1")...), &out, &errb)
	return code, out.String(), errb.String()
}

func TestAGoodReviewMergesAndPostsNothing(t *testing.T) {
	f := &reviewFake{reviewer: "bob", body: "head " + reviewHead + "\nVerdict: SOUND"}
	code, out, errb := reviewRun(t, f, "--review", reviewURL)
	if code != 0 || !f.merged {
		t.Fatalf("code %d merged %v: %s", code, f.merged, errb)
	}
	if len(f.comments) != 0 {
		t.Errorf("a review needs no stamp, got %q", f.comments)
	}
	if !strings.Contains(out, "by bob, not the head author alice") {
		t.Errorf("the pass is not said:\n%s", out)
	}
	// The merge is bound to the reviewed commit: GitHub refuses a head that moved.
	if !strings.Contains(f.mergeBody, `"sha":"`+reviewHead+`"`) {
		t.Errorf("the merge request carries no expected head: %s", f.mergeBody)
	}
}

// The reviewer is the head author's account: not a pass, a stamped waiver.
func TestAnAttestedSelfReviewIsStampedWithoutIndependence(t *testing.T) {
	f := &reviewFake{reviewer: "alice", body: "Verdict: MERGE\n" + reviewHead + "\nReviewed-by: 2 agents, claude-opus-4, claude-sonnet-5"}
	code, out, errb := reviewRun(t, f, "--review", reviewURL)
	if code != 0 || !f.merged || !strings.Contains(out, "NOT independent") {
		t.Fatalf("code %d merged %v out %q err %q", code, f.merged, out, errb)
	}
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], "Merged WITHOUT independent review") ||
		!strings.Contains(f.comments[0], "head "+reviewHead) {
		t.Errorf("stamp = %q", f.comments)
	}
}

// The summary links two per-agent verdicts bound to the head: the line and the
// stamp say so and never claim a self-review.
func TestPerAgentVerdictsAreStampedAsAgents(t *testing.T) {
	pr := "https://github.com/go-gitsafe/gitsafe/pull/1"
	f := &reviewFake{reviewer: "alice",
		body: "Verdict: MERGE\n" + reviewHead + "\n" + pr + "#issuecomment-21\n" + pr + "#issuecomment-22\nReviewed-by: 2 agents, m",
		agents: map[string]string{
			"21": reviewHead + "\nReviewer-agent: a1 (m)\nVerdict: MERGE-OK",
			"22": reviewHead + "\nReviewer-agent: a2 (m)\nVerdict: SOUND",
		}}
	code, out, errb := reviewRun(t, f, "--review", reviewURL)
	if code != 0 || !f.merged {
		t.Fatalf("code %d merged %v: %s", code, f.merged, errb)
	}
	if !strings.Contains(out, "reviewed by 2 independent adversarial AI agents (` m `)") || strings.Contains(out, "NOT independent") ||
		strings.Contains(out, "not independent of the head author") {
		t.Errorf("out = %q", out)
	}
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], "reviewed by 2 independent adversarial AI agents (` m `)") ||
		strings.Contains(f.comments[0], "WITHOUT independent review") || !strings.Contains(f.comments[0], "head "+reviewHead) {
		t.Errorf("stamp = %q", f.comments)
	}
}

func TestAnUnindependentStampThatCannotBePostedDoesNotMerge(t *testing.T) {
	f := &reviewFake{reviewer: "alice", body: "Verdict: MERGE\n" + reviewHead + "\nReviewed-by: 1 agent, x", stampStatus: http.StatusForbidden}
	code, _, errb := reviewRun(t, f, "--review", reviewURL)
	if code != 1 || f.merged || !strings.Contains(errb, "could not be posted") {
		t.Errorf("code %d merged %v stderr %q", code, f.merged, errb)
	}
}

func TestTheUnindependentStampIsCorrectedWhenTheMergeFails(t *testing.T) {
	f := &reviewFake{reviewer: "alice", body: "Verdict: MERGE\n" + reviewHead + "\nReviewed-by: 1 agent, x", mergeStatus: http.StatusConflict}
	code, _, _ := reviewRun(t, f, "--review", reviewURL)
	if code != 1 || f.merged || len(f.comments) != 2 || !strings.Contains(f.comments[1], "did NOT happen") {
		t.Errorf("code %d merged %v comments %q", code, f.merged, f.comments)
	}
}

// ghmerge used to answer 0 to an already merged pull request before it read the
// review it was given.
func TestAnAlreadyMergedPullRequestStillHasItsReviewRead(t *testing.T) {
	bad := &reviewFake{reviewer: "bob", body: reviewHead + "\nVerdict: BLOCK", alreadyMerged: true}
	if code, _, errb := reviewRun(t, bad, "--review", reviewURL); code != 1 || !strings.Contains(errb, "its verdict is BLOCK") {
		t.Errorf("a bad review of a merged pull request: code %d stderr %q", code, errb)
	}
	unread := &reviewFake{reviewStatus: http.StatusInternalServerError, alreadyMerged: true}
	if code, _, _ := reviewRun(t, unread, "--review", reviewURL); code != 5 {
		t.Errorf("an unreadable review of a merged pull request: code %d", code)
	}
	good := &reviewFake{reviewer: "bob", body: "Verdict: SOUND\n" + reviewHead, alreadyMerged: true}
	if code, out, _ := reviewRun(t, good, "--review", reviewURL); code != 0 || !strings.Contains(out, "already merged") || good.merged {
		t.Errorf("a good review of a merged pull request: code %d out %q", code, out)
	}
}

func TestEveryBadReviewRefusesAndNothingIsWritten(t *testing.T) {
	for name, c := range map[string]struct{ reviewer, body, want string }{
		"wrong sha":     {"bob", "Verdict: SOUND\n" + strings.Repeat("a", 40), "does not hold the full head SHA"},
		"short sha":     {"bob", "Verdict: SOUND\n" + reviewHead[:10], "abbreviation"},
		"no verdict":    {"bob", reviewHead + " looks fine to me", "no line `Verdict:"},
		"prose verdict": {"bob", reviewHead + " Do not MERGE", "no line `Verdict:"},
		"block":         {"bob", reviewHead + "\nVerdict: BLOCK", "its verdict is BLOCK"},
		"defect":        {"bob", reviewHead + "\nVerdict: MERGE\nVerdict: DEFECT", "its verdict is DEFECT"},
		"self review":   {"alice", "Verdict: SOUND\n" + reviewHead, "self-review"},
		"not attesting": {"alice", "Verdict: SOUND\n" + reviewHead + "\nReviewed-by: me", "self-review"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &reviewFake{reviewer: c.reviewer, body: c.body}
			code, _, errb := reviewRun(t, f, "--review", reviewURL)
			if code != 1 || f.merged || len(f.comments) != 0 || !strings.Contains(errb, c.want) {
				t.Errorf("code %d merged %v comments %q stderr %q, want exit 1 and %q", code, f.merged, f.comments, errb, c.want)
			}
		})
	}
}

func TestAnUnreadableReviewIsStatusFiveAndNeverAPass(t *testing.T) {
	for _, st := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusInternalServerError} {
		f := &reviewFake{reviewStatus: st}
		code, _, errb := reviewRun(t, f, "--review", reviewURL)
		if code != 5 || f.merged || !strings.Contains(errb, "UNREAD") {
			t.Errorf("status %d: code %d merged %v stderr %q", st, code, f.merged, errb)
		}
	}
}

func TestAReviewOnAnotherPullRequestRefusesWithoutAskingForIt(t *testing.T) {
	f := &reviewFake{}
	code, _, errb := reviewRun(t, f, "--review", "https://github.com/go-gitsafe/gitsafe/pull/2#pullrequestreview-11")
	if code != 1 || f.merged || !strings.Contains(errb, "proves nothing here") {
		t.Errorf("code %d merged %v stderr %q", code, f.merged, errb)
	}
	for _, r := range f.requests {
		if strings.Contains(r, "reviews") {
			t.Errorf("it read %s", r)
		}
	}
}

func TestNeitherFlagRefusesBeforeAnyRequest(t *testing.T) {
	f := &reviewFake{}
	code, _, errb := reviewRun(t, f)
	if code != 1 || f.merged || !strings.Contains(errb, "fails closed") {
		t.Errorf("code %d merged %v stderr %q", code, f.merged, errb)
	}
	if len(f.requests) != 0 {
		t.Errorf("it asked GitHub before refusing: %q", f.requests)
	}
}

func TestMisuseOfTheReviewFlagsIsStatusTwo(t *testing.T) {
	for name, args := range map[string][]string{
		"both":            {"--review", reviewURL, "--no-review", "why"},
		"empty waiver":    {"--no-review", "  "},
		"empty review":    {"--review", " "},
		"empty, not set":  {"--no-review", ""},
		"empty and given": {"--review", "", "--no-review", "x"},
	} {
		f := &reviewFake{}
		if code, _, _ := reviewRun(t, f, args...); code != 2 || f.merged || len(f.requests) != 0 {
			t.Errorf("%s: code %d requests %q", name, code, f.requests)
		}
	}
}

func TestTheWaiverIsStampedInPublicBeforeTheMerge(t *testing.T) {
	f := &reviewFake{}
	code, out, errb := reviewRun(t, f, "--no-review", "docs only,\n a typo")
	if code != 0 || !f.merged {
		t.Fatalf("code %d merged %v: %s", code, f.merged, errb)
	}
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], "WITHOUT review evidence (--no-review): ` docs only, a typo `") ||
		!strings.Contains(f.comments[0], "head "+reviewHead) {
		t.Fatalf("stamp = %q", f.comments)
	}
	stamp, merge := -1, -1
	for i, r := range f.requests {
		switch {
		case strings.HasPrefix(r, "POST") && strings.HasSuffix(r, "/comments"):
			stamp = i
		case strings.HasPrefix(r, "PUT") && strings.HasSuffix(r, "/merge"):
			merge = i
		}
	}
	if stamp < 0 || merge < 0 || stamp > merge {
		t.Errorf("the stamp must come first: %q", f.requests)
	}
	if !strings.Contains(out, "review gate WAIVED") {
		t.Errorf("stdout = %q", out)
	}
}

func TestAWaiverThatCannotBeStampedDoesNotMerge(t *testing.T) {
	f := &reviewFake{stampStatus: http.StatusForbidden}
	code, _, errb := reviewRun(t, f, "--no-review", "why")
	if code != 1 || f.merged || !strings.Contains(errb, "could not be posted") {
		t.Errorf("code %d merged %v stderr %q", code, f.merged, errb)
	}
}

func TestTheStampIsCorrectedWhenTheMergeFails(t *testing.T) {
	f := &reviewFake{mergeStatus: http.StatusMethodNotAllowed}
	code, _, _ := reviewRun(t, f, "--no-review", "why")
	if code != 1 || f.merged || len(f.comments) != 2 || !strings.Contains(f.comments[1], "did NOT happen") {
		t.Errorf("code %d merged %v comments %q", code, f.merged, f.comments)
	}
}

func TestTheReviewFlagsAreDocumented(t *testing.T) {
	var out bytes.Buffer
	c := RootCmd()
	c.SetOut(&out)
	c.SetArgs([]string{"--help"})
	_ = c.Execute()
	for _, w := range []string{"--review", "--no-review", "Reviewed-by", "ATTESTATION, not proof of identity", "40-character", "exit status 5"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("--help lacks %q", w)
		}
	}
}

// The head commit's author is the account of the commit's e-mail, which the
// committer sets freely: a reviewer who OPENED the pull request is not
// independent, however the commit reads.
func TestAReviewerWhoOpenedThePullRequestIsNotIndependent(t *testing.T) {
	bad := &reviewFake{reviewer: "bob", opener: "bob", body: reviewHead + "\nVerdict: SOUND"}
	code, _, errb := reviewRun(t, bad, "--review", reviewURL)
	if code != 1 || bad.merged || !strings.Contains(errb, "self-review") {
		t.Errorf("code %d merged %v stderr %q", code, bad.merged, errb)
	}
	att := &reviewFake{reviewer: "bob", opener: "bob", body: reviewHead + "\nVerdict: SOUND\nReviewed-by: 1 agent, opus"}
	code, _, errb = reviewRun(t, att, "--review", reviewURL)
	stamped := strings.Contains(strings.Join(att.comments, "\n"), "WITHOUT independent review")
	if code != 0 || !att.merged || !stamped {
		t.Errorf("attested: code %d merged %v stamped %v stderr %q", code, att.merged, stamped, errb)
	}
	// No opener in the answer: refused (fail closed), never the weak check.
	none := &reviewFake{reviewer: "bob", noOpener: true, body: reviewHead + "\nVerdict: SOUND"}
	if code, _, errb := reviewRun(t, none, "--review", reviewURL); code != 1 || none.merged || !strings.Contains(errb, "fail closed") {
		t.Errorf("no opener: code %d merged %v stderr %q", code, none.merged, errb)
	}
	other := &reviewFake{reviewer: "bob", opener: "carol", body: reviewHead + "\nVerdict: SOUND"}
	if code, _, errb := reviewRun(t, other, "--review", reviewURL); code != 0 || !other.merged {
		t.Errorf("a reviewer who is not the opener: code %d stderr %q", code, errb)
	}
}
