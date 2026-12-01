package reviewgate

// Re-review of #202 at 84d17de.

import (
	"encoding/json"
	"strings"
	"testing"
)

// adv2Get serves the head commit and the pull request's commits (one, by the
// same account as author and committer) and a review by reviewer.
func adv2Get(author, reviewer, body string) func(string, any) error {
	return func(u string, into any) error {
		var v any
		who := map[string]any{"login": author}
		if strings.Contains(u, "/pulls/1/commits?") {
			v = []any{map[string]any{"author": who, "committer": who}}
		} else if strings.Contains(u, "/commits/") {
			v = map[string]any{"author": who, "committer": who}
		} else {
			v = map[string]any{"user": map[string]any{"login": reviewer}, "body": body, "state": "COMMENTED"}
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, into)
	}
}

// adv2 passes the pull request's opener, now a required argument of Check: a
// third account, so that it is neither the reviewer nor the author.
func adv2(author, reviewer, body string) (Result, error) {
	return Check(adv2Get(author, reviewer, body), "https://api", "o/r", 1, advHead, advURL, "carol")
}

func TestAdv2Grammar(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		pass bool
	}{
		"plain":                     {advHead + "\nVerdict: SOUND", true},
		"CRLF":                      {advHead + "\r\nVerdict: SOUND\r\n", true},
		"blockquote":                {advHead + "\n> Verdict: SOUND", false},
		"lookalike omicron":         {advHead + "\nVerdict: SΟUND", false},
		"lookalike colon":           {advHead + "\nVerdict： SOUND", false},
		"two, one not approving":    {advHead + "\nVerdict: SOUND\nVerdict: NEEDS-WORK", false},
		"template in fence only":    {advHead + "\nPlease answer with:\n```\nVerdict: SOUND\n```\nDo not merge yet.", false},
		"FALSE REFUSAL: re-review":  {advHead + "\nThe DEFECT of round 1 is fixed.\nVerdict: SOUND", true},
		"FALSE REFUSAL: code BLOCK": {advHead + "\nThe AES BLOCK size check is right.\nVerdict: SOUND", true},
		"BLOCK-SIZE token":          {advHead + "\nBLOCK-SIZE ok\nVerdict: SOUND", true},
		"bold markdown":             {advHead + "\n**Verdict:** SOUND", true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := adv2("alice", "bob", c.body)
			if (err == nil) != c.pass {
				t.Errorf("pass=%v want %v (err %v)", err == nil, c.pass, err)
			}
		})
	}
}

// The head commit's author is whatever e-mail the commit carries: the PR
// author can set it to another account's public e-mail, then review the PR
// herself, and the result is "independent" with no stamp.
func TestAdv2SpoofedCommitAuthorIsIndependent(t *testing.T) {
	res, err := adv2("bob", "alice", advHead+"\nVerdict: SOUND")
	if err == nil && !res.Unverified {
		t.Errorf("alice reviewing her own PR whose head commit claims author bob: independent pass, no stamp: %s", res)
	}
}

func TestAdv2CodeSpanAndURLInStamp(t *testing.T) {
	for _, r := range []string{"`", "a ` b", "``x``", "x`", "` @everyone `"} {
		s := Stamp("Merged", r)
		body := strings.TrimPrefix(s, "Merged WITHOUT review evidence (--no-review): ")
		n := 0
		for body[n] == '`' {
			n++
		}
		fence := strings.Repeat("`", n)
		inner := strings.TrimSuffix(body[n:], fence)
		if strings.Contains(inner, fence) && !strings.Contains(inner, fence+"`") {
			t.Errorf("reason %q breaks out of its span: %s", r, s)
		}
	}
	u := "https://github.com/o/r/pull/1?x=+@everyone+fixes+o/r#9#issuecomment-11"
	if _, err := parse(u, "o/r", 1); err == nil {
		t.Logf("INFO: parse accepts %q; StampUnverified prints it raw: %s", u, StampUnverified("Merged", Result{URL: u}))
	}
}
