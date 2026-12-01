package reviewgate

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// prGetter serves a head commit by alice (author and committer), a review by
// reviewer, and the pull request's commit list through pages(page).
func prGetter(reviewer, body string, pages func(page int) ([]any, error)) func(string, any) error {
	alice := map[string]any{"login": "alice"}
	return func(u string, into any) error {
		var v any
		switch {
		case strings.Contains(u, "/pulls/7/commits?"):
			var page int
			if _, err := fmt.Sscanf(u[strings.Index(u, "&page=")+1:], "page=%d", &page); err != nil {
				return err
			}
			list, err := pages(page)
			if err != nil {
				return err
			}
			v = list
		case strings.Contains(u, "/commits/"):
			v = map[string]any{"author": alice, "committer": alice}
		default:
			v = review(reviewer, body)
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, into)
	}
}

func commit(author, committer any) map[string]any {
	c := map[string]any{}
	if author != nil {
		c["author"] = map[string]any{"login": author}
	}
	if committer != nil {
		c["committer"] = map[string]any{"login": committer}
	}
	return c
}

func checkPR(reviewer, body string, pages func(int) ([]any, error)) (Result, error) {
	return Check(prGetter(reviewer, body, pages), "https://api", repo, 7, head, rv, "dave")
}

func TestEveryCommitOfThePullRequestIsComparedWithTheReviewer(t *testing.T) {
	good := "Verdict: SOUND\n" + head
	attested := good + "\nReviewed-by: 1 agent, opus"
	for name, c := range map[string]struct {
		list    []any
		pass    bool
		refusal string
	}{
		"all commits by alice":      {[]any{commit("alice", "alice")}, true, ""},
		"earlier author is bob":     {[]any{commit("bob", "alice"), commit("alice", "alice")}, false, "self-review"},
		"earlier committer is bob":  {[]any{commit("alice", "bob"), commit("alice", "alice")}, false, "self-review"},
		"earlier author is null":    {[]any{commit(nil, "alice"), commit("alice", "alice")}, false, "no GitHub account"},
		"earlier committer is null": {[]any{commit("alice", nil), commit("alice", "alice")}, false, "no GitHub account"},
		"login is an empty string":  {[]any{commit("", "alice")}, false, "no GitHub account"},
	} {
		t.Run(name, func(t *testing.T) {
			pages := func(int) ([]any, error) { return c.list, nil }
			res, err := checkPR("bob", good, pages)
			if c.pass {
				if err != nil || res.Unverified {
					t.Fatalf("res %+v err %v", res, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.refusal) {
				t.Fatalf("err = %v, want %q", err, c.refusal)
			}
			if res, err = checkPR("bob", attested, pages); err != nil || !res.Unverified {
				t.Errorf("attested: res %+v err %v: want a stamped waiver", res, err)
			}
		})
	}
}

// All fleet sessions push and comment as ONE account: an AI review then has the
// author's login. With the attestation that is a stamped pass worded neutrally,
// never a refusal that pushes people to --no-review.
func TestAnAIReviewByTheSameAccountIsAStampedPass(t *testing.T) {
	body := "Verdict: SOUND\n" + head + "\nReviewed-by: 1 agent, opus"
	pages := func(int) ([]any, error) { return []any{commit("alice", "alice")}, nil }
	res, err := checkPR("alice", body, pages)
	if err != nil || !res.Unverified || !res.Attested {
		t.Fatalf("res %+v err %v: want a stamped pass", res, err)
	}
	stamp := StampUnverified("Merged", res)
	if !strings.Contains(stamp, "review by the same account as the author (AI review attestation)") {
		t.Errorf("stamp = %q", stamp)
	}
	if strings.Contains(stamp, "refus") {
		t.Errorf("stamp reads as a refusal: %q", stamp)
	}
}

func TestTheCommitListIsPaginatedAndBounded(t *testing.T) {
	good := "Verdict: SOUND\n" + head
	full := make([]any, commitPage)
	for i := range full {
		full[i] = commit("alice", "alice")
	}
	// The reviewer's own commit sits on the second page.
	pages := func(p int) ([]any, error) {
		if p == 1 {
			return full, nil
		}
		return []any{commit("bob", "bob")}, nil
	}
	if _, err := checkPR("bob", good, pages); err == nil || !strings.Contains(err.Error(), "self-review") {
		t.Errorf("a commit on page 2: err = %v", err)
	}
	// Never a short page: more than the bound is UNREAD, not a pass.
	// Past the bound the list is read no further: erroring there turns a removed
	// bound into a failing test instead of an endless loop.
	endless := func(p int) ([]any, error) {
		if p > maxCommitPages {
			t.Errorf("page %d read past the bound of %d", p, maxCommitPages)
			return nil, errors.New("past the bound")
		}
		return full, nil
	}
	if _, err := checkPR("bob", good, endless); !IsUnread(err) {
		t.Errorf("endless list: err = %v, want UNREAD", err)
	}
	failing := func(int) ([]any, error) { return nil, errors.New("boom") }
	if _, err := checkPR("bob", good, failing); !IsUnread(err) {
		t.Errorf("unreadable list: err = %v, want UNREAD", err)
	}
}

func TestAnEmptyOpenerFailsClosed(t *testing.T) {
	for _, o := range []string{"", "  "} {
		_, err := Check(prGetter("bob", "Verdict: SOUND\n"+head, func(int) ([]any, error) { return nil, nil }),
			"https://api", repo, 7, head, rv, o)
		if err == nil || IsUnread(err) || !strings.Contains(err.Error(), "fail closed") {
			t.Errorf("opener %q: err = %v", o, err)
		}
	}
}

// What Markdown lets precede or surround a line must not hide a blocking verdict
// from the parser, nor let a quoted or commented one count.
func TestVerdictMarkdownForms(t *testing.T) {
	ok := "Verdict: SOUND\n"
	for body, pass := range map[string]bool{
		ok + "*Verdict:* DEFECT":                  false,
		ok + "_Verdict:_ BLOCK":                   false,
		ok + "## Verdict: DEFECT":                 false,
		ok + "- Verdict: DEFECT":                  false,
		ok + "* Verdict: DEFECT":                  false,
		ok + "1. Verdict: DEFECT":                 false,
		ok + "- **Verdict:** DEFECT":              false,
		ok + "> Verdict: DEFECT":                  true,
		"- Verdict: SOUND":                        true,
		"## Verdict: SOUND":                       true,
		"<!-- Verdict: SOUND -->\nnothing":        false,
		ok + "<!-- Verdict: DEFECT -->":           true,
		ok + "<!-- unclosed\nVerdict: BLOCK":      true,
		ok + "    Verdict: DEFECT":                true, // an indented code block
		ok + "\tVerdict: DEFECT":                  true,
		ok + "   Verdict: DEFECT":                 false, // up to 3 spaces is still a paragraph
		"   ```\nVerdict: DEFECT\n   ```\n" + ok:  true,
		"````\n```\nVerdict: DEFECT\n````\n" + ok: true,  // a shorter run does not close it
		"~~~\nVerdict: DEFECT\n```\n~~~\n" + ok:   true,  // another character does not close it
		"```go`x\nVerdict: DEFECT\n" + ok:         false, // a backtick in the info string: not a fence
	} {
		_, err := checkPR("bob", head+"\n"+body, func(int) ([]any, error) { return []any{commit("alice", "alice")}, nil })
		if (err == nil) != pass {
			t.Errorf("body %q: pass %v want %v (%v)", body, err == nil, pass, err)
		}
	}
}
