package reviewgate

import (
	"fmt"
	"strings"
	"testing"
)

const (
	sum   = prURL + "#issuecomment-100"
	c1    = prURL + "#issuecomment-101"
	c2    = prURL + "#issuecomment-102"
	c3    = prURL + "#issuecomment-103"
	stale = "ffffffffffffffffffffffffffffffffffffffff"
)

func agentBody(sha, verdict, agent string) string {
	s := "head " + sha + "\n"
	if agent != "" {
		s += "Reviewer-agent: " + agent + "\n"
	}
	if verdict != "" {
		s += "Verdict: " + verdict + "\n"
	}
	return s
}

func summary(links ...string) string {
	return "Summary for " + head + "\n- " + strings.Join(links, "\n- ") + "\n\nReviewed-by: 2 agent(s), claude-opus-5-5\nVerdict: MERGE-OK"
}

func TestPerAgentVerdicts(t *testing.T) {
	good1 := review(author, agentBody(head, "MERGE-OK", "a1 (claude-opus-5-5)"))
	good2 := review(author, agentBody(head, "SOUND", "a2 (claude-opus-5-5)"))
	other := "https://github.com/o/r/pull/8#issuecomment-101"
	cases := []struct {
		name     string
		sum      string
		items    map[string]map[string]any
		agents   int
		refuse   bool
		unread   bool
		contains string
	}{
		{"two agents", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": good2}, 2, false, false, "reviewed by 2 independent adversarial AI agents (claude-opus-5-5)"},
		{"summary self-link ignored", summary(sum, c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": good2}, 2, false, false, ""},
		{"one agent only", summary(c1), map[string]map[string]any{"issues/comments/101": good1}, 0, false, false, ""},
		{"no links", summary(), nil, 0, false, false, ""},
		{"link to another PR", summary(other, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": good2}, 0, false, false, ""},
		{"stale sha", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(stale, "MERGE-OK", "a2 (m)"))}, 0, false, false, ""},
		{"abbreviated sha", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head[:12], "MERGE-OK", "a2 (m)"))}, 0, false, false, ""},
		{"duplicate ids", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "MERGE-OK", "A1 (claude-opus-5-5)"))}, 0, false, false, ""},
		{"missing agent line", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "MERGE-OK", ""))}, 0, false, false, ""},
		{"missing verdict", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "", "a2 (m)"))}, 0, false, false, ""},
		{"one CHANGES among MERGE-OKs", summary(c1, c2, c3), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": good2, "issues/comments/103": review(author, agentBody(head, "CHANGES", "a3 (m)"))}, 0, true, false, "CHANGES"},
		{"DEFECT refuses", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "DEFECT", "a2 (m)"))}, 0, true, false, "DEFECT"},
		{"unreadable link", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1}, 0, false, false, ""},
		{"api says other PR", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": func() map[string]any {
			m := review(author, agentBody(head, "MERGE-OK", "a2 (m)"))
			m["issue_url"] = "https://api.github.com/repos/o/r/issues/8"
			return m
		}()}, 0, false, false, ""},
		{"two models", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "MERGE-OK", "a2 (claude-sonnet-5)"))}, 2, false, false, "claude-opus-5-5, claude-sonnet-5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			items := map[string]map[string]any{"issues/comments/100": review(author, c.sum)}
			for k, v := range c.items {
				items[k] = v
			}
			res, err := run(t, newFake(items), sum)
			if c.refuse {
				if err == nil || !strings.Contains(err.Error(), c.contains) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !res.Unverified || res.Agents != c.agents {
				t.Fatalf("res = %+v", res)
			}
			s, st := res.String(), StampUnverified("Merged", res)
			if c.agents == 0 {
				if !strings.Contains(s, "NOT independent (reviewer alice, head author alice): a Reviewed-by line, an attestation and not identity proof") ||
					!strings.Contains(st, "WITHOUT independent review") {
					t.Errorf("fallback wording changed: %q / %q", s, st)
				}
				return
			}
			for _, x := range []string{s, st} {
				for _, w := range []string{"reviewed by 2 independent adversarial AI agents", c1, c2, "each bound to 0123456", "same GitHub account (alice)", "not proven by identity", c.contains} {
					if !strings.Contains(x, w) {
						t.Errorf("%q lacks %q", x, w)
					}
				}
				if strings.Contains(x, "NOT independent") || strings.Contains(x, "WITHOUT") {
					t.Errorf("must not claim self-review: %q", x)
				}
			}
		})
	}
}

func TestMoreThanMaxLinkedIsNotUpgraded(t *testing.T) {
	items := map[string]map[string]any{}
	var links []string
	for i := 0; i <= MaxLinked; i++ {
		links = append(links, fmt.Sprintf("%s#issuecomment-%d", prURL, 200+i))
		items[fmt.Sprintf("issues/comments/%d", 200+i)] = review(author, agentBody(head, "MERGE", fmt.Sprintf("a%d (m)", i)))
	}
	items["issues/comments/100"] = review(author, summary(links...))
	res, err := run(t, newFake(items), sum)
	if err != nil || res.Agents != 0 || !res.Unverified {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	// Exactly MaxLinked is read.
	items["issues/comments/100"] = review(author, summary(links[:MaxLinked]...))
	res, err = run(t, newFake(items), sum)
	if err != nil || res.Agents != MaxLinked {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestIndependentReviewerKeepsItsClassification(t *testing.T) {
	items := map[string]map[string]any{
		"issues/comments/100": review("bob", summary(c1, c2)),
		"issues/comments/101": review(author, agentBody(head, "MERGE", "a1 (m)")),
		"issues/comments/102": review(author, agentBody(head, "MERGE", "a2 (m)")),
	}
	res, err := run(t, newFake(items), sum)
	if err != nil || res.Unverified || res.Agents != 0 || !strings.Contains(res.String(), "by bob, not the head author alice") {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestMixedAccountsAreNamed(t *testing.T) {
	items := map[string]map[string]any{
		"issues/comments/100": review(author, summary(c1, c2)),
		"issues/comments/101": review(author, agentBody(head, "MERGE", "a1 (m)")),
		"issues/comments/102": review("carol", agentBody(head, "MERGE", "a2 (m)")),
	}
	res, err := run(t, newFake(items), sum)
	if err != nil || res.Agents != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if s := res.String(); !strings.Contains(s, "GitHub accounts alice, carol") || strings.Contains(s, "same GitHub account") {
		t.Errorf("%q", s)
	}
}

func TestReviewerAgentLine(t *testing.T) {
	for _, c := range []struct {
		body, id, model string
		ok              bool
	}{
		{"Reviewer-agent: a1 (claude-opus-5-5)", "a1", "claude-opus-5-5", true},
		{"x\nReviewer-agent: a1 (m 1)\n", "a1", "m 1", true},
		{"Reviewer-agent: a1", "", "", false},
		{"Reviewer-agent: a1 ()", "", "", false},
		{"Reviewer-agent: a1 (m) trailing", "", "", false},
		{"Reviewer-agent: a1 (m)\nReviewer-agent: a2 (m)", "", "", false},
		{"```\nReviewer-agent: a1 (m)\n```", "", "", false},
		{"    Reviewer-agent: a1 (m)", "", "", false},
		{"<!-- Reviewer-agent: a1 (m) -->", "", "", false},
		{"", "", "", false},
	} {
		id, model, ok := ReviewerAgent(c.body)
		if id != c.id || model != c.model || ok != c.ok {
			t.Errorf("%q = %q %q %v", c.body, id, model, ok)
		}
	}
}

func TestLinkedComments(t *testing.T) {
	body := "see " + c1 + ", " + c2 + " and " + c1 + " (" + prURL + "#pullrequestreview-5)\n```\n" + c3 + "\n```"
	links, here := LinkedComments(body, repo, 7)
	if !here || len(links) != 3 || links[0] != c1 || links[1] != c2 || links[2] != prURL+"#pullrequestreview-5" {
		t.Fatalf("links=%v here=%v", links, here)
	}
	_, here = LinkedComments(body+"\nhttps://github.com/x/y/pull/7#issuecomment-1", repo, 7)
	if here {
		t.Error("a link to another repository must clear allHere")
	}
	if l, h := LinkedComments("no links", repo, 7); len(l) != 0 || !h {
		t.Errorf("%v %v", l, h)
	}
}

func FuzzParsers(f *testing.F) {
	for _, s := range []string{
		"Reviewer-agent: a1 (m)", "see " + c1 + " " + c2, "```\nReviewer-agent: x (y)\n```", "<!--", "Reviewer-agent: (", "\x00\xff",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if id, model, ok := ReviewerAgent(s); ok && (id == "" || model == "" || strings.ContainsAny(id, " \t()")) {
			t.Fatalf("ok with id %q model %q", id, model)
		}
		links, _ := LinkedComments(s, repo, 7)
		seen := map[string]bool{}
		for _, l := range links {
			if seen[l] || !strings.HasPrefix(l, "https://github.com/") {
				t.Fatalf("bad link list %v", links)
			}
			seen[l] = true
		}
	})
}

// A getter that fails AND fills its target with a passing comment: only the
// error may decide, so an unread link can never upgrade.
func TestAnErroringReadNeverUpgradesWhateverItFilled(t *testing.T) {
	f := newFake(map[string]map[string]any{
		"issues/comments/100": review(author, summary(c1, c2)),
		"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "a1 (m)")),
		"issues/comments/102": review(author, agentBody(head, "MERGE-OK", "a2 (m)")),
	})
	api := f.serve(t)
	ok := getter(t)
	liar := func(u string, into any) error {
		err := ok(u, into)
		if strings.HasSuffix(u, "/issues/comments/102") {
			return fmt.Errorf("status 502 after a partial body")
		}
		return err
	}
	res, err := Check(liar, api, repo, 7, head, sum, "opener")
	if err != nil || res.Agents != 0 || !res.Unverified {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}
