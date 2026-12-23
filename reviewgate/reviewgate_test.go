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
	commitAuthor  string // "" answers author:null
	commitStatus  int
	commitsStatus int                       // when set, the pull request's commit list answers it
	shas          []string                  // commits of the pull request, by sha
	rawCommits    []byte                    // when set, the pull request's commit list verbatim
	items         map[string]map[string]any // path under /repos/o/r/ -> object
}

func (f *fake) serve(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/o/r/")
		if path == "pulls/7/commits" {
			if f.commitsStatus != 0 {
				w.WriteHeader(f.commitsStatus)
				return
			}
			if f.rawCommits != nil {
				_, _ = w.Write(f.rawCommits)
				return
			}
			var a any
			if f.commitAuthor != "" {
				a = map[string]any{"login": f.commitAuthor}
			}
			list := []any{map[string]any{"author": a, "committer": a}}
			for _, s := range f.shas {
				list = append(list, map[string]any{"sha": s, "author": a, "committer": a})
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		if strings.HasPrefix(path, "commits/") {
			if f.commitStatus != 0 {
				w.WriteHeader(f.commitStatus)
				return
			}
			var a any
			if f.commitAuthor != "" {
				a = map[string]any{"login": f.commitAuthor}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"author": a, "committer": a})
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
	return map[string]any{"user": map[string]any{"login": user}, "body": body, "state": "COMMENTED",
		"issue_url": "https://api.github.com/repos/o/r/issues/7"}
}

func run(t *testing.T, f *fake, url string) (Result, error) {
	t.Helper()
	api := f.serve(t)
	return Check(getter(t), api, repo, 7, head, url, "opener")
}

func newFake(items map[string]map[string]any) *fake {
	return &fake{commitAuthor: author, items: items, shas: []string{head, old, stale}}
}

const rv = prURL + "#pullrequestreview-11"

func TestAGoodReviewByAnotherPersonPasses(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "head "+head+"\nVerdict: MERGE-OK")})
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
				f := newFake(map[string]map[string]any{c.path: review("bob", "Verdict: "+w+"\r\n"+strings.ToUpper(head))})
				if res, err := run(t, f, prURL+c.frag); err != nil || res.Word != w {
					t.Errorf("res %+v err %v", res, err)
				}
			})
		}
	}
}

func TestTheIssuesFormOfTheURLIsAccepted(t *testing.T) {
	f := newFake(map[string]map[string]any{"issues/comments/12": review("bob", "Verdict: SOUND\n"+head)})
	if _, err := run(t, f, "https://github.com/o/r/issues/7#issuecomment-12"); err != nil {
		t.Error(err)
	}
}

func TestAWrongSHAIsRefused(t *testing.T) {
	other := strings.Repeat("f", 40)
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+other)})
	_, err := run(t, f, rv)
	if err == nil || IsUnread(err) || !strings.Contains(err.Error(), "does not hold the full head SHA") {
		t.Errorf("err = %v", err)
	}
}

func TestAShortSHAIsRefusedAndSaidToBeShort(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+head[:12])})
	_, err := run(t, f, rv)
	if err == nil || !strings.Contains(err.Error(), "abbreviation") {
		t.Errorf("err = %v", err)
	}
	// A run longer than the SHA that merely CONTAINS it is not the SHA either.
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+head+"0")})
	if _, err := run(t, f, rv); err == nil || strings.Contains(err.Error(), "abbreviation") {
		t.Errorf("err = %v", err)
	}
}

// Prose is never read for a verdict: negations, plurals and conditions all hold
// an approving word (review of #202).
func TestAMissingVerdictLineIsRefused(t *testing.T) {
	for _, body := range []string{
		head, head + " merge it please", head + " MERGED", head + " Block-less", head + " MERGE", head + " SOUND",
		head + " Do not MERGE: two holes.", head + " Verdict: not MERGE-OK.", head + " The design is NOT SOUND.",
		head + " I cannot APPROVE this yet.", head + " 2 MUST DEFECTS. MERGE after fixes.",
		head + " CHANGES REQUESTED; MERGE only after.", head + "\n> Verdict: MERGE", head + "\n    Verdict: MERGE",
		head + "\nverdict: MERGE", head + "\nVERDICT: MERGE",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "no line `Verdict:") {
			t.Errorf("body %q: err = %v", body, err)
		}
	}
}

func TestAVerdictLineWithAnotherWordIsRefused(t *testing.T) {
	for _, line := range []string{
		"Verdict: not MERGE-OK", "Verdict: MERGE after fixes", "Verdict:", "Verdict: merge", "Verdict: MERGE-OK.", "Verdict: DEFECTS",
		"Verdict: SOUND\nVerdict: MERGE after fixes",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", head+"\n"+line)})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "is not one of") {
			t.Errorf("line %q: err = %v", line, err)
		}
	}
}

func TestTwoApprovingVerdictLinesThatAgreeAreTheWord(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", head+"\n  Verdict:   SOUND \t\nVerdict: SOUND\n")})
	if res, err := run(t, f, rv); err != nil || res.Word != "SOUND" {
		t.Errorf("res %+v err %v", res, err)
	}
}

func TestABlockingVerdictLineRefusesEvenBesideAnApprovingOne(t *testing.T) {
	for _, body := range []string{
		head + "\nVerdict: BLOCK", head + "\nVerdict: DEFECT", head + "\nVerdict: MERGE\nVerdict: DEFECT",
		head + "\nVerdict: DEFECT\nVerdict: APPROVE", head + "\n**Verdict:** BLOCK",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "its verdict is") {
			t.Errorf("body %q: err = %v", body, err)
		}
	}
}

// DEFECT and BLOCK in prose are ordinary words (a re-review says the defect of
// round 1 is fixed; AES has a block size): only a Verdict line judges.
func TestBlockingWordsInProseRefuseNothing(t *testing.T) {
	for _, body := range []string{
		head + " DEFECT found earlier, fixed\nVerdict: MERGE", head + "\nVerdict: MERGE\nbut one DEFECT.",
		head + " BLOCK\nVerdict: APPROVE", head + "\nThe AES BLOCK size is right.\nVerdict: SOUND",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); err != nil {
			t.Errorf("body %q: %v", body, err)
		}
	}
}

// A fenced block quotes text (the template the reviewer was asked to fill in); a
// bold line is the same line in Markdown.
func TestAFencedVerdictIsQuotedAndABoldOneCounts(t *testing.T) {
	for body, pass := range map[string]bool{
		head + "\n```\nVerdict: SOUND\n```":                 false,
		head + "\n~~~\nVerdict: SOUND\n~~~":                 false,
		head + "\n```\nVerdict: BLOCK\n```\nVerdict: SOUND": true,
		head + "\n```\nVerdict: SOUND\n```\nVerdict: SOUND": true,
		head + "\n```\nunclosed\nVerdict: SOUND":            false,
		head + "\n**Verdict:** SOUND":                       true,
		head + "\n**Verdict: SOUND**":                       true,
		head + "\n**Verdict:** DEFECT\nVerdict: SOUND":      false,
		head + "\nsome **bold** text\nVerdict: SOUND":       true,
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
		if _, err := run(t, f, rv); (err == nil) != pass {
			t.Errorf("body %q: pass %v want %v (%v)", body, err == nil, pass, err)
		}
	}
}

// commitGetter serves a head commit with the given author and committer logins
// and a review by reviewer.
func commitGetter(author, committer, reviewer, body string) func(string, any) error {
	return func(u string, into any) error {
		var v any
		c := map[string]any{}
		if author != "" {
			c["author"] = map[string]any{"login": author}
		}
		if committer != "" {
			c["committer"] = map[string]any{"login": committer}
		}
		switch {
		case strings.Contains(u, "/pulls/7/commits?"):
			v = []any{c}
		case strings.Contains(u, "/commits/"):
			v = c
		default:
			v = review(reviewer, body)
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, into)
	}
}

// The commit's author is the account of the e-mail it carries, which its
// committer sets freely: the committer and the opener are compared too.
func TestTheReviewerMustDifferFromAuthorCommitterAndOpener(t *testing.T) {
	good := "Verdict: SOUND\n" + head
	attested := good + "\nReviewed-by: 1 agent, opus"
	for name, c := range map[string]struct {
		author, committer, reviewer string
		opener                      string
		independent                 bool
		refusal                     string // what an unattested refusal says
	}{
		"all different":         {"alice", "carol", "bob", "dave", true, ""},
		"no committer":          {"alice", "", "bob", "dave", false, "no GitHub account"},
		"empty opener":          {"alice", "carol", "bob", "", false, "fail closed"},
		"reviewer is author":    {"alice", "carol", "alice", "dave", false, "self-review"},
		"reviewer is committer": {"alice", "carol", "carol", "dave", false, "self-review"},
		"reviewer is opener":    {"alice", "carol", "dave", "dave", false, "self-review"},
		"opener, other case":    {"alice", "carol", "Dave", "dave", false, "self-review"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Check(commitGetter(c.author, c.committer, c.reviewer, good), "https://api", repo, 7, head, rv, c.opener)
			if c.independent {
				if err != nil || res.Unverified {
					t.Errorf("res %+v err %v", res, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Errorf("unattested: err = %v, want %q", err, c.refusal)
			}
			if c.opener == "" {
				return // an empty opener is refused whatever the body says
			}
			res, err = Check(commitGetter(c.author, c.committer, c.reviewer, attested), "https://api", repo, 7, head, rv, c.opener)
			if err != nil || !res.Unverified || !res.Attested {
				t.Fatalf("attested: res %+v err %v", res, err)
			}
			s := StampUnverified("Merged", res)
			if !strings.Contains(s, "WITHOUT independent review") || (c.committer != "" && !strings.Contains(s, "committer "+c.committer)) ||
				!strings.Contains(s, "opened by dave") {
				t.Errorf("stamp = %q", s)
			}
		})
	}
}

// Only a submitted, public review counts: PENDING is visible to its author alone.
func TestOnlyAnApprovedOrCommentedReviewCounts(t *testing.T) {
	for _, st := range []string{"CHANGES_REQUESTED", "DISMISSED", "PENDING", "", "approved"} {
		it := review("bob", "Verdict: MERGE\n"+head)
		it["state"] = st
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": it})
		if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "only an APPROVED or COMMENTED review") {
			t.Errorf("state %q: err = %v", st, err)
		}
	}
	it := review("bob", "Verdict: MERGE\n"+head)
	it["state"] = "APPROVED"
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": it})
	if _, err := run(t, f, rv); err != nil {
		t.Errorf("an APPROVED review: %v", err)
	}
	// A comment has no state; one that has an odd state is refused all the same.
	it = review("bob", "Verdict: MERGE\n"+head)
	it["state"] = "PENDING"
	f = newFake(map[string]map[string]any{"issues/comments/12": it})
	if _, err := run(t, f, prURL+"#issuecomment-12"); err == nil {
		t.Error("a comment in the state PENDING passed")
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
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+head)})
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
		it := review("bob", "Verdict: MERGE\n"+head)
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
	it := review("bob", "Verdict: MERGE\n"+head)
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
		if _, err := Check(getter(t), "http://unused.invalid", repo, 7, head, u, "opener"); err == nil || IsUnread(err) {
			t.Errorf("%q: err = %v", u, err)
		}
	}
	_ = f
}

func TestAShortHeadSHAGivenByTheCallerIsRefused(t *testing.T) {
	if _, err := Check(getter(t), "http://unused.invalid", repo, 7, head[:7], rv, "opener"); err == nil || !strings.Contains(err.Error(), "full 40-hex") {
		t.Errorf("err = %v", err)
	}
}

// The head author's own account (an AI reviewer under it) cannot show a different
// reviewer: with a Reviewed-by line it is a WAIVER the caller stamps, never a
// silent pass (fleettools#398 asks for someone other than the head author).
func TestASelfReviewIsRefusedAndTheAttestationMakesItAStampedWaiver(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("Alice", "Verdict: MERGE\n"+head)})
	_, err := run(t, f, rv)
	if err == nil || !strings.Contains(err.Error(), "self-review") {
		t.Errorf("err = %v", err)
	}
	for _, line := range []string{
		"Reviewed-by: 2 agents, claude-opus-4, claude-sonnet-5",
		"  reviewed-by: 1 agent, claude-opus-4",
		"Reviewed-by: 3 agent(s), opus",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("alice", "Verdict: SOUND\n"+head+"\n"+line+"\n")})
		res, err := run(t, f, rv)
		if err != nil || !res.Attested || !res.Unverified {
			t.Errorf("%q: %+v %v", line, res, err)
		}
		if s := res.String(); !strings.Contains(s, "NOT independent") || !strings.Contains(s, "not identity proof") {
			t.Errorf("String = %q", s)
		}
		if s := StampUnverified("Merged", res); !strings.HasPrefix(s, "Merged WITHOUT independent review") ||
			!strings.Contains(s, rv) || !strings.Contains(s, "by alice") || !strings.Contains(s, "author is alice") {
			t.Errorf("stamp = %q", s)
		}
	}
	for _, line := range []string{
		"Reviewed-by: 0 agents, opus", "Reviewed-by: agents, opus", "Reviewed-by: 2 agents", "Reviewed-by: 2 agents,",
		"I said Reviewed-by: 2 agents, opus", "Reviewed-by: 2 humans, opus",
	} {
		f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("alice", "Verdict: SOUND\n"+head+"\n"+line+"\n")})
		if _, err := run(t, f, rv); err == nil {
			t.Errorf("%q was accepted as an attestation", line)
		}
	}
}

func TestAHeadAuthorWithNoAccountNeedsTheAttestation(t *testing.T) {
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+head)})
	f.commitAuthor = ""
	if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "no GitHub account") {
		t.Errorf("err = %v", err)
	}
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", "Verdict: MERGE\n"+head+"\nReviewed-by: 1 agent, opus")})
	f.commitAuthor = ""
	res, err := run(t, f, rv)
	if err != nil || !res.Unverified {
		t.Errorf("res %+v err %v", res, err)
	}
	if s := StampUnverified("Tagged", res); !strings.Contains(s, "author is unknown") {
		t.Errorf("stamp = %q", s)
	}
}

// A reviewer with no account (a deleted user: login null) cannot be shown to differ.
func TestAReviewerWithNoAccountIsNotIndependent(t *testing.T) {
	it := review("", "Verdict: MERGE\n"+head)
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": it})
	if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), "no GitHub account") {
		t.Errorf("err = %v", err)
	}
	it = review("", "Verdict: MERGE\n"+head+"\nReviewed-by: 1 agent, opus")
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": it})
	res, err := run(t, f, rv)
	if err != nil || !res.Unverified || !strings.Contains(res.String(), "reviewer unknown") {
		t.Errorf("res %v err %v", res, err)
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
	if s := Stamp("Merged", why); s != "Merged WITHOUT review evidence (--no-review): ` docs only typo `" {
		t.Errorf("stamp = %q", s)
	}
}

// An invisible reason reads as empty or as something else (review of #202).
func TestAnInvisibleReasonIsRefused(t *testing.T) {
	for _, r := range []string{"\x00\x01", string(rune(0x200b)), "docs" + string(rune(0x200b)) + "only", "a" + string(rune(0x202e)) + "b", "\x7f", "x" + string(rune(0x2060)) + "y", string(rune(0xfeff)) + "why"} {
		if _, err := Waiver(r); err == nil {
			t.Errorf("Waiver(%q) accepted an invisible reason", r)
		}
	}
	if _, err := Waiver("    "); err == nil {
		t.Error("only spaces was accepted")
	}
	if why, err := Waiver("fix déjà vu, 日本語"); err != nil || why != "fix déjà vu, 日本語" {
		t.Errorf("a plain non-ASCII reason: %q %v", why, err)
	}
}

// The reason lands in a public comment: a mention, a reference or an HTML comment
// in it must stay inert, whatever backticks it holds.
func TestTheStampKeepsTheReasonInertInACodeSpan(t *testing.T) {
	for reason, want := range map[string]string{
		"@everyone fixes other/repo#5 <!-- x -->": "` @everyone fixes other/repo#5 <!-- x --> `",
		"a ` b":      "`` a ` b ``",
		"a `` b ` c": "``` a `` b ` c ```",
		"`":          "`` ` ``",
	} {
		if s := Stamp("Merged", reason); s != "Merged WITHOUT review evidence (--no-review): "+want {
			t.Errorf("Stamp(%q) = %q", reason, s)
		}
	}
}

func TestMissingNamesBothWaysOut(t *testing.T) {
	m := Missing("ghmerge")
	for _, w := range []string{"--review", "--no-review", "40-character", "Verdict: MERGE", "Reviewed-by", "WITHOUT independent review", "ghmerge fails closed"} {
		if !strings.Contains(m, w) {
			t.Errorf("Missing lacks %q: %s", w, m)
		}
	}
}
