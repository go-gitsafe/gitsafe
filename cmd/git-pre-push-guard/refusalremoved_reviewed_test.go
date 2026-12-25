package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/ghbudget"
)

const (
	rvURL    = "https://github.com/o/r.git"
	rvPulls  = "/repos/o/r/pulls?state=open&per_page=100&head=o%3Atopic"
	rvCom    = "/repos/o/r/issues/7/comments?per_page=100"
	rvRev    = "/repos/o/r/pulls/7/reviews?per_page=100"
	rvValue  = "g.go:F: why" // the value of rrT
	rvOnePR  = `[{"number":7,"head":{"ref":"topic","repo":{"full_name":"O/R"}}}]`
	rvBadSHA = "0000000000000000000000000000000000000000"
)

type rvAnswer struct {
	status int
	body   string
	link   string
	err    error
}

type rvFake struct {
	answers map[string]rvAnswer
	asked   []string
}

func (f *rvFake) get(path string) (int, http.Header, []byte, error) {
	f.asked = append(f.asked, path)
	// A reader that does not stop by itself is stopped here, so that the test
	// fails on an assertion rather than by running out of time.
	if len(f.asked) > 3*maxReviewPages {
		return 500, http.Header{}, []byte(`{"message":"asked too often"}`), nil
	}
	a, ok := f.answers[path]
	if !ok {
		return 404, http.Header{}, []byte(`{"message":"Not Found"}`), nil
	}
	h := http.Header{}
	if a.link != "" {
		h.Set("Link", a.link)
	}
	if a.status == 0 {
		a.status = 200
	}
	return a.status, h, []byte(a.body), a.err
}

// rvBody is a review that satisfies every condition for the commit sha.
func rvBody(id, sha string) string {
	return "Reviewer-agent: " + id + " (claude-opus-5-5)\n" +
		"Reviewed-by: 1 agent, claude-opus-5-5\n" +
		"Commit " + sha + "\n\n" +
		"```\nRefusal-Removed: " + rvValue + "\n```\n\n" +
		"Verdict: MERGE-OK\n"
}

type rvItem struct {
	ID          int    `json:"id"`
	Body        string `json:"body"`
	State       string `json:"state,omitempty"`
	Association string `json:"author_association"`
	CreatedAt   string `json:"created_at,omitempty"`
	SubmittedAt string `json:"submitted_at,omitempty"`
}

func rvLater() string { return time.Now().Add(time.Hour).UTC().Format(time.RFC3339) }

func rvComment(id int, body string) rvItem {
	return rvItem{ID: id, Body: body, Association: "OWNER", CreatedAt: rvLater()}
}

func rvJSON(t *testing.T, items ...rvItem) string {
	t.Helper()
	if items == nil {
		items = []rvItem{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// rvSetup makes a trailer commit on topic, installs the fake and returns it
// with the commit; the pull request holds two good reviews.
func rvSetup(t *testing.T) (*rvFake, string) {
	t.Helper()
	work, _ := rrRepo(t)
	sha := rrTrailerCommit(t, work)
	f := &rvFake{answers: map[string]rvAnswer{
		rvPulls: {body: rvOnePR},
		rvCom:   {body: rvJSON(t, rvComment(1, rvBody("alice", sha)), rvComment(2, rvBody("bob", sha)))},
		rvRev:   {body: "[]"},
	}}
	savedSrc, savedAsk := reviewSource, askRemote
	t.Cleanup(func() { reviewSource, askRemote = savedSrc, savedAsk })
	reviewSource = f
	askRemote = func(string) *remoteAnswer { return nil }
	t.Setenv(ghbudget.SessionEnv, "a-session")
	return f, sha
}

func rvJudge(t *testing.T, url, remoteRef, sha string) (int, string) {
	t.Helper()
	var errb strings.Builder
	refs := "refs/heads/topic " + sha + " " + remoteRef + " " + strings.Repeat("0", 40) + "\n"
	code := judgeRefusalRemoved([]string{"origin", url}, []byte(refs), &errb)
	return code, errb.String()
}

func TestAReviewedTrailerIsPublished(t *testing.T) {
	f, sha := rvSetup(t)
	code, said := rvJudge(t, rvURL, "refs/heads/topic", sha)
	if code != 0 || !strings.Contains(said, "pull/7 (alice, bob)") || !strings.Contains(said, sha) {
		t.Fatalf("code = %d; stderr:\n%s", code, said)
	}
	if len(f.asked) != 3 {
		t.Fatalf("asked %v", f.asked)
	}
}

func TestAReviewAndACommentOnTwoPagesCount(t *testing.T) {
	f, sha := rvSetup(t)
	f.answers[rvCom] = rvAnswer{body: rvJSON(t, rvComment(1, rvBody("alice", sha))), link: `<https://api.github.com/page2>; rel="next"`}
	f.answers["/page2"] = rvAnswer{body: "[]"}
	rev := rvItem{ID: 3, Body: rvBody("bob", sha), State: "COMMENTED", Association: "MEMBER", SubmittedAt: rvLater()}
	f.answers[rvRev] = rvAnswer{body: rvJSON(t, rev)}
	if code, said := rvJudge(t, rvURL, "refs/heads/topic", sha); code != 0 {
		t.Fatalf("code = %d; stderr:\n%s", code, said)
	}
}

// Each condition fails on its own: everything else is as in the passing case.
func TestEachMissingConditionRefuses(t *testing.T) {
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	// with replaces the second review by the one change makes of a good one.
	with := func(change func(*rvItem, string)) func(*testing.T, *rvFake, string) {
		return func(t *testing.T, f *rvFake, sha string) {
			second := rvComment(2, rvBody("bob", sha))
			change(&second, sha)
			f.answers[rvCom] = rvAnswer{body: rvJSON(t, rvComment(1, rvBody("alice", sha)), second)}
		}
	}
	replace := func(a, b string) func(*testing.T, *rvFake, string) {
		return with(func(i *rvItem, sha string) {
			i.Body = strings.Replace(i.Body, strings.ReplaceAll(a, "SHA", sha), strings.ReplaceAll(b, "SHA", sha[:12]), 1)
		})
	}
	third := func(it rvItem) func(*testing.T, *rvFake, string) {
		return func(t *testing.T, f *rvFake, sha string) {
			f.answers[rvCom] = rvAnswer{body: rvJSON(t, rvComment(1, rvBody("alice", sha)), rvComment(2, rvBody("bob", sha)), it)}
		}
	}
	answer := func(path string, a rvAnswer) func(*testing.T, *rvFake, string) {
		return func(_ *testing.T, f *rvFake, _ string) { f.answers[path] = a }
	}
	cases := []struct {
		name string
		do   func(*testing.T, *rvFake, string)
		want string
	}{
		{"one review only", func(t *testing.T, f *rvFake, sha string) {
			f.answers[rvCom] = rvAnswer{body: rvJSON(t, rvComment(1, rvBody("alice", sha)))}
		}, "1 qualifying reviewer(s)"},
		{"the same reviewer id twice", replace("bob", "Alice"), "1 qualifying reviewer(s)"},
		{"no Reviewer-agent line", replace("Reviewer-agent:", "Reviewer:"), "no single `Reviewer-agent"},
		{"two Reviewer-agent lines", with(func(i *rvItem, _ string) { i.Body += "Reviewer-agent: carol (m)\n" }), "no single `Reviewer-agent"},
		{"a truncated SHA", replace("SHA", "SHA"), "full 40-character SHA"},
		{"another SHA", replace("SHA", rvBadSHA), "full 40-character SHA"},
		{"no Verdict", replace("Verdict: MERGE-OK", "MERGE-OK"), "no approving `Verdict:`"},
		{"a Verdict bound to another commit", replace("Verdict: MERGE-OK", "Verdict: MERGE-OK at "+rvBadSHA), "no approving `Verdict:`"},
		{"no Reviewed-by", replace("Reviewed-by:", "Read-by:"), "no `Reviewed-by"},
		{"a paraphrased trailer", replace(rvValue, "g.go:F: because"), "does not quote the trailer"},
		{"a trailer quoted in a hidden comment", replace(rvValue, "x <!-- "+rvValue+" -->"), "does not quote the trailer"},
		{"a review older than the commit", with(func(i *rvItem, _ string) { i.CreatedAt = old }), "older than the commit"},
		{"a stranger", with(func(i *rvItem, _ string) { i.Association = "NONE" }), "not an owner, member or collaborator"},
		{"a review with no date", with(func(i *rvItem, _ string) { i.CreatedAt = "" }), "no readable date"},
		{"a DEFECT beside two approvals", third(rvComment(3, "Verdict: DEFECT")), "comment 3 objects"},
		{"a BLOCK from a stranger", third(rvItem{ID: 3, Body: "**Verdict:** BLOCK", Association: "NONE", CreatedAt: rvLater()}), "objects"},
		{"a CHANGES_REQUESTED review", answer(rvRev, rvAnswer{body: `[{"id":9,"state":"CHANGES_REQUESTED","submitted_at":"2099-01-01T00:00:00Z"}]`}), "review 9 objects"},
		{"a dismissed review does not count", func(t *testing.T, f *rvFake, sha string) {
			f.answers[rvCom] = rvAnswer{body: rvJSON(t, rvComment(1, rvBody("alice", sha)))}
			f.answers[rvRev] = rvAnswer{body: rvJSON(t, rvItem{ID: 2, Body: rvBody("bob", sha), State: "DISMISSED", Association: "OWNER", SubmittedAt: rvLater()})}
		}, "1 qualifying reviewer(s)"},
		// Two before none: without the count check, the first of two is taken.
		{"two pull requests", answer(rvPulls, rvAnswer{body: `[{"number":7,"head":{"ref":"topic","repo":{"full_name":"o/r"}}},{"number":8,"head":{"ref":"topic","repo":{"full_name":"o/r"}}}]`}), "2 open pull requests"},
		{"no pull request", answer(rvPulls, rvAnswer{body: "[]"}), "0 open pull requests"},
		{"a pull request from a fork", answer(rvPulls, rvAnswer{body: `[{"number":7,"head":{"ref":"topic","repo":{"full_name":"x/r"}}}]`}), "0 open pull requests"},
		{"a 401", answer(rvPulls, rvAnswer{status: 401, body: `{"message":"Bad credentials"}`}), "401"},
		{"a 403 on the comments", answer(rvCom, rvAnswer{status: 403, body: `{"message":"API rate limit exceeded"}`}), "403"},
		{"a failure names the pull request read", answer(rvCom, rvAnswer{status: 403, body: `{}`}), "pull request https://github.com/o/r/pull/7: GET "},
		{"a 404 on the reviews", answer(rvRev, rvAnswer{status: 404, body: `{}`}), "404"},
		{"a network error", answer(rvCom, rvAnswer{err: errors.New("request failed")}), "request failed"},
		{"an answer that is not JSON", answer(rvCom, rvAnswer{body: "<html>"}), "not a list"},
		{"a null answer", answer(rvRev, rvAnswer{body: "null"}), "not a list"},
		{"an unread next page", func(_ *testing.T, f *rvFake, _ string) {
			a := f.answers[rvCom]
			a.link = `<https://api.github.com/page2>; rel="next"`
			f.answers[rvCom] = a
		}, "GET /page2"},
		{"a next page on another host", func(_ *testing.T, f *rvFake, _ string) {
			a := f.answers[rvCom]
			a.link = `<https://evil.example/page2>; rel="next"`
			f.answers[rvCom] = a
		}, "left unread"},
		{"a listing that never ends", answer(rvCom, rvAnswer{body: "[]", link: "<https://api.github.com" + rvCom + `>; rel="next"`}), "not read to its end"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, sha := rvSetup(t)
			c.do(t, f, sha)
			code, said := rvJudge(t, rvURL, "refs/heads/topic", sha)
			if code != 1 || !strings.Contains(said, c.want) || !strings.Contains(said, "The one other route is review") {
				t.Fatalf("code = %d, want %q; stderr:\n%s", code, c.want, said)
			}
		})
	}
}

func TestOnlyAGitHubBranchCanBeReviewed(t *testing.T) {
	f, sha := rvSetup(t)
	for _, c := range []struct{ url, ref, want string }{
		{"https://example.invalid/o/r.git", "refs/heads/topic", "not a github.com repository"},
		{rvURL, "refs/tags/v1", "is not a branch"},
		{rvURL, "refs/heads/", "is not a branch"},
	} {
		if code, said := rvJudge(t, c.url, c.ref, sha); code != 1 || !strings.Contains(said, c.want) {
			t.Fatalf("%v: code = %d; stderr:\n%s", c, code, said)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("asked %v", f.asked)
	}
}

func TestReviewNeedsACommitDate(t *testing.T) {
	rvSetup(t)
	err := reviewedRemovals(rvURL, []reviewedPush{{remoteRef: "refs/heads/topic", found: []removalAnswer{{commit: rvBadSHA, line: rvValue}}}}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "git could not read the committer date") {
		t.Fatal(err)
	}
}

// git prints nothing for a date it cannot parse: that is not the year 1970.
func TestReviewRefusesAMalformedCommitDate(t *testing.T) {
	work, _ := rrRepo(t)
	tree := rrGit(t, work, "rev-parse", "HEAD^{tree}")
	rrWrite(t, work, "raw-commit", "tree "+tree+"\nauthor a <a@example.invalid> 1 +0000\ncommitter a <a@example.invalid> never\n\nm\n")
	sha := rrGit(t, work, "hash-object", "-t", "commit", "-w", "--literally", "raw-commit")
	when, err := committerDate(sha)
	if err == nil || !strings.Contains(err.Error(), "is not a number") {
		t.Fatal(when, err)
	}
}

// The real reader goes through ghsaAPI, under the push's deadline.
func TestTheReviewReaderUsesTheGitHubClient(t *testing.T) {
	saved := ghsaAPI
	t.Cleanup(func() { ghsaAPI = saved })
	ghsaAPI = func(path string) (int, http.Header, []byte, error) { return 200, nil, []byte(path), nil }
	if _, _, b, err := (ghFileReader{}).get("/x"); err != nil || string(b) != "/x" {
		t.Fatal(string(b), err)
	}
}

// FuzzAssessReview: whatever a comment holds, it attests only when it holds the
// commit's full SHA and the trailer value, and names an id.
func FuzzAssessReview(f *testing.F) {
	const sha = "382815b8d309149b7523255d87f0d37b3d0da640"
	f.Add(rvBody("alice", sha))
	f.Add(rvBody("alice", sha[:12]))
	f.Add("Reviewer-agent: a (m)\n<!-- " + sha + " " + rvValue + "\nVerdict: MERGE")
	f.Add("```\nVerdict: MERGE\n" + sha)
	f.Fuzz(func(t *testing.T, body string) {
		id, why := assessReview(body, sha, []string{rvValue})
		if len(why) > 0 {
			if id != "" {
				t.Fatalf("an id with objections: %q %v", id, why)
			}
			return
		}
		if id == "" || id != strings.ToLower(id) || !strings.Contains(strings.ToLower(body), sha) || !strings.Contains(body, rvValue) {
			t.Fatalf("attested by %q: %q", body, id)
		}
	})
}
