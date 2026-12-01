package reviewgate

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	head   = "0123456789abcdef0123456789abcdef01234567"
	repo   = "o/r"
	prURL  = "https://github.com/o/r/pull/7"
	author = "alice"
)

// fake is GitHub, for the three kinds of review URL and the head commit.
type fake struct {
	commitAuthor string // "" answers author:null
	commitStatus int
	items        map[string]map[string]any // path under /repos/o/r/ -> object
}

func (f *fake) serve(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/")
		if path == "commits/"+head {
			if f.commitStatus != 0 {
				w.WriteHeader(f.commitStatus)
				return
			}
			var a any
			if f.commitAuthor != "" {
				a = map[string]any{"login": f.commitAuthor}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"author": a})
			return
		}
		if it, ok := f.items[path]; ok {
			_ = json.NewEncoder(w).Encode(it)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func getter(t *testing.T) func(string, any) error {
	return func(u string, into any) error {
		resp, err := http.Get(u)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return json.NewDecoder(resp.Body).Decode(into)
	}
}

func review(user, body string) map[string]any {
	return map[string]any{"user": map[string]any{"login": user}, "body": body, "state": "COMMENTED"}
}

func run(t *testing.T, f *fake, url string) (Result, error) {
	t.Helper()
	api := f.serve(t)
	return Check(getter(t), api, repo, 7, head, url)
}

func newFake(items map[string]map[string]any) *fake {
	return &fake{commitAuthor: author, items: items}
}

const rv = prURL + "#pullrequestreview-11"

func TestAGoodReviewByAnotherPersonPasses(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "head "+head+" verdict: MERGE-OK")})
	res, err := run(t, f, rv)
	if err != nil {
		t.Fatal(err)
	}
	if res.Word != "MERGE-OK" || res.Attested || res.Reviewer != "bob" || res.HeadAuthor != author {
		t.Errorf("result = %+v", res)
	}
	if s := res.String(); !strings.Contains(s, "by bob, not the head author alice") || !strings.Contains(s, "MERGE-OK") {
		t.Errorf("String = %q", s)
	}
}

func TestEveryApprovingWordAndEveryURLKindPasses(t *testing.T) {
	for _, w := range []string{"MERGE", "MERGE-OK", "SOUND", "APPROVE"} {
		for kind, c := range map[string]struct{ frag, path string }{
			"review":  {"#pullrequestreview-11", "pulls/7/reviews/11"},
			"comment": {"#issuecomment-12", "issues/comments/12"},
			"inline":  {"#discussion_r13", "pulls/comments/13"},
		} {
			t.Run(w+"/"+kind, func(t *testing.T) {
				f := newFake(map[string]map[string]any{c.path: review("bob", w+" "+strings.ToUpper(head))})
				if res, err := run(t, f, prURL+c.frag); err != nil || res.Word != w {
					t.Errorf("res %+v err %v", res, err)
				}
			})
		}
	}
}

func TestTheIssuesFormOfTheURLIsAccepted(t *testing.T) {
	f := newFake(map[string]map[string]any{"issues/comments/12": review("bob", "SOUND "+head)})
	if _, err := run(t, f, "https://github.com/o/r/issues/7#issuecomment-12"); err != nil {
		t.Error(err)
	}
}

func TestAWrongSHAIsRefused(t *testing.T) {
	other := strings.Repeat("f", 40)
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+other)})
	_, err := run(t, f, rv)
	if err == nil || IsUnread(err) || !strings.Contains(err.Error(), "does not hold the full head SHA") {
		t.Errorf("err = %v", err)
	}
}

func TestAShortSHAIsRefusedAndSaidToBeShort(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+head[:12])})
	_, err := run(t, f, rv)
	if err == nil || !strings.Contains(err.Error(), "abbreviation") {
		t.Errorf("err = %v", err)
	}
	// A run longer than the SHA that merely CONTAINS it is not the SHA either.
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+head+"0")})
	if _, err := run(t, f, rv); err == nil || strings.Contains(err.Error(), "abbreviation") {
		t.Errorf("err = %v", err)
	}
}

func TestAMissingVerdictIsRefused(t *testing.T) {
	for _, body := range []string{head, head + " merge it please", head + " MERGED", head + " Block-less"} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "no verdict word") {
			t.Errorf("body %q: err = %v", body, err)
		}
	}
}

func TestABlockingVerdictRefusesEvenBesideAnApprovingOne(t *testing.T) {
	for _, body := range []string{head + " BLOCK", head + " DEFECT found", head + " MERGE but one DEFECT.", head + " (APPROVE) BLOCK"} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "its verdict is") {
			t.Errorf("body %q: err = %v", body, err)
		}
	}
}

func TestABlockingReviewStateRefuses(t *testing.T) {
	for _, st := range []string{"CHANGES_REQUESTED", "DISMISSED"} {
		it := review("bob", "MERGE "+head)
		it["state"] = st
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": it})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), st) {
			t.Errorf("%s: err = %v", st, err)
		}
	}
}

func TestAnUnreadableReviewIsUnreadNeverAPass(t *testing.T) {
	f := newFake(nil) // every review URL is a 404
	_, err := run(t, f, rv)
	if !IsUnread(err) || !strings.Contains(err.Error(), "UNREAD") {
		t.Errorf("err = %v", err)
	}
	var u *UnreadError
	if !errors.As(err, &u) || u.Unwrap() == nil {
		t.Error("the cause is lost")
	}
}

func TestAnUnreadableHeadCommitIsUnread(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+head)})
	f.commitStatus = http.StatusForbidden
	if _, err := run(t, f, rv); !IsUnread(err) {
		t.Errorf("err = %v", err)
	}
}

func TestAReviewOnAnotherPullRequestIsRefused(t *testing.T) {
	f := newFake(nil)
	for _, u := range []string{
		"https://github.com/o/r/pull/8#pullrequestreview-11",
		"https://github.com/o/other/pull/7#pullrequestreview-11",
	} {
		if _, err := run(t, f, u); err == nil || IsUnread(err) || !strings.Contains(err.Error(), "proves nothing here") {
			t.Errorf("%s: err = %v", u, err)
		}
	}
	// The API's own pointers are checked too, for a comment that says otherwise.
	for _, field := range []string{"issue_url", "pull_request_url"} {
		it := review("bob", "MERGE "+head)
		it[field] = "https://api.github.com/repos/o/r/issues/9"
		path := "issues/comments/12"
		url := prURL + "#issuecomment-12"
		if field == "pull_request_url" {
			path, url = "pulls/comments/13", prURL+"#discussion_r13"
		}
		f := newFake(map[string]map[string]any{path: it})
		if _, err := run(t, f, url); err == nil || !strings.Contains(err.Error(), "is not on o/r#7") {
			t.Errorf("%s: err = %v", field, err)
		}
	}
	it := review("bob", "MERGE "+head)
	it["issue_url"] = "https://api.github.com/repos/o/r/issues/7"
	it["pull_request_url"] = "https://api.github.com/repos/o/r/pulls/7"
	f = newFake(map[string]map[string]any{"issues/comments/12": it})
	if _, err := run(t, f, prURL+"#issuecomment-12"); err != nil {
		t.Errorf("a comment that points at this pull request was refused: %v", err)
	}
}

func TestBadURLsAreRefusedBeforeAnyRead(t *testing.T) {
	f := newFake(nil)
	for _, u := range []string{
		"", "::", "http://github.com/o/r/pull/7#issuecomment-1", "https://example.com/o/r/pull/7#issuecomment-1",
		prURL, prURL + "#issuecomment-", prURL + "#issuecomment-x", prURL + "#issuecomment-0", prURL + "#something-1",
	} {
		if _, err := Check(getter(t), "http://unused.invalid", repo, 7, head, u); err == nil || IsUnread(err) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
	_ = f
}

func TestAShortHeadSHAGivenByTheCallerIsRefused(t *testing.T) {
	if _, err := Check(getter(t), "http://unused.invalid", repo, 7, head[:7], rv); err == nil || !strings.Contains(err.Error(), "full 40-hex") {
		t.Errorf("err = %v", err)
	}
}

func TestASelfReviewIsRefusedAndTheAttestationRescuesIt(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("Alice", "MERGE "+head)})
	_, err := run(t, f, rv)
	if err == nil || !strings.Contains(err.Error(), "self-review") {
		t.Errorf("err = %v", err)
	}
	for _, line := range []string{
		"Reviewed-by: 2 agents, claude-opus-4, claude-sonnet-5",
		"  reviewed-by: 1 agent, claude-opus-4",
		"Reviewed-by: 3 agent(s), opus",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("alice", "SOUND "+head+"\n"+line+"\n")})
		res, err := run(t, f, rv)
		if err != nil || !res.Attested {
			t.Errorf("%q: %+v %v", line, res, err)
		}
		if s := res.String(); !strings.Contains(s, "attestation, not identity proof") {
			t.Errorf("String = %q", s)
		}
	}
	for _, line := range []string{
		"Reviewed-by: 0 agents, opus", "Reviewed-by: agents, opus", "Reviewed-by: 2 agents", "Reviewed-by: 2 agents,",
		"I said Reviewed-by: 2 agents, opus", "Reviewed-by: 2 humans, opus",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("alice", "SOUND "+head+"\n"+line+"\n")})
		if _, err := run(t, f, rv); err == nil {
			t.Errorf("%q was accepted as an attestation", line)
		}
	}
}

func TestAHeadAuthorWithNoAccountNeedsTheAttestation(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+head)})
	f.commitAuthor = ""
	if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "no GitHub account") {
		t.Errorf("err = %v", err)
	}
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "MERGE "+head+"\nReviewed-by: 1 agent, opus")})
	f.commitAuthor = ""
	if _, err := run(t, f, rv); err != nil {
		t.Error(err)
	}
}

func TestTheWaiverNeedsAReasonAndIsStamped(t *testing.T) {
	if _, err := Waiver("  \n\t"); err == nil || !strings.Contains(err.Error(), "needs a reason") {
		t.Errorf("err = %v", err)
	}
	why, err := Waiver("  docs only\n typo  ")
	if err != nil || why != "docs only typo" {
		t.Errorf("why = %q, %v", why, err)
	}
	if s := Stamp("Merged", why); s != "Merged WITHOUT review evidence (--no-review): docs only typo" {
		t.Errorf("stamp = %q", s)
	}
}

func TestMissingNamesBothWaysOut(t *testing.T) {
	m := Missing("ghmerge")
	for _, w := range []string{"--review", "--no-review", "40-character", "Reviewed-by", "ghmerge fails closed"} {
		if !strings.Contains(m, w) {
			t.Errorf("Missing lacks %q: %s", w, m)
		}
	}
}
