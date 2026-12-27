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

// Part of the key is not the key, and more than the key is not either.
func TestIsAgentLineNeedsTheWholeKey(t *testing.T) {
	for line, want := range map[string]bool{
		"Reviewer: a2 (m)": false, "Reviewer-agen: a2 (m)": false, "r: x": false,
		": x": false, "Reviewer-agent: x": true,
	} {
		if got := isAgentLine(line); got != want {
			t.Errorf("isAgentLine(%q) = %v", line, got)
		}
	}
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
		{"two agents", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": good2}, 2, false, false, "reviewed by 2 independent adversarial AI agents (` claude-opus-5-5 `)"},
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
		{"two models", summary(c1, c2), map[string]map[string]any{"issues/comments/101": good1, "issues/comments/102": review(author, agentBody(head, "MERGE-OK", "a2 (claude-sonnet-5)"))}, 2, false, false, "` claude-opus-5-5 `, ` claude-sonnet-5 `"},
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
	if err != nil || res.Agents != 0 || !res.Unverified {
		t.Fatalf("an outside account must never upgrade: res=%+v err=%v", res, err)
	}
	// ... but its blocking verdict still refuses.
	items["issues/comments/102"] = review("carol", agentBody(head, "DEFECT", "a2 (m)"))
	if _, err := run(t, newFake(items), sum); err == nil || !strings.Contains(err.Error(), "DEFECT") {
		t.Fatalf("err = %v", err)
	}
}

func TestOutsideAccountsNeverUpgrade(t *testing.T) {
	for _, l := range []string{"mallory", "eve[bot]"} {
		res, err := secRun(t, summary(c1, c2), map[string]map[string]any{
			"issues/comments/101": review(l, agentBody(head, "MERGE-OK", "a1 (m)")),
			"issues/comments/102": review(l, agentBody(head, "MERGE-OK", "a2 (m)")),
		})
		if err != nil || res.Agents != 0 {
			t.Errorf("%s: res=%+v err=%v", l, res, err)
		}
	}
}

func secRun(t *testing.T, sumBody string, items map[string]map[string]any) (Result, error) {
	t.Helper()
	all := map[string]map[string]any{"issues/comments/100": review(author, sumBody)}
	for k, v := range items {
		all[k] = v
	}
	return run(t, newFake(all), sum)
}

// MUST 1: a blocking linked verdict refuses whatever the order or the number of links.
func TestABlockingLinkRefusesWhateverTheOrder(t *testing.T) {
	defect := review(author, agentBody(head, "DEFECT", "a2 (m)"))
	good := review(author, agentBody(head, "MERGE-OK", "a1 (m)"))
	foreign := "https://github.com/o/r/pull/8#issuecomment-1"
	var many []string
	manyItems := map[string]map[string]any{}
	for i := 0; i <= MaxLinked; i++ { // 11 links, the last one DEFECT
		many = append(many, fmt.Sprintf("%s#issuecomment-%d", prURL, 200+i))
		v := "MERGE-OK"
		if i == MaxLinked-1 {
			v = "DEFECT" // the 10th: inside the scanned window
		}
		manyItems[fmt.Sprintf("issues/comments/%d", 200+i)] = review(author, agentBody(head, v, fmt.Sprintf("a%d (m)", i)))
	}
	for name, c := range map[string]struct {
		links []string
		items map[string]map[string]any
	}{
		"stale approval first, DEFECT second": {[]string{c1, c2}, map[string]map[string]any{"issues/comments/101": review(author, agentBody(stale, "MERGE-OK", "a1 (m)")), "issues/comments/102": defect}},
		"DEFECT first, stale second":          {[]string{c1, c2}, map[string]map[string]any{"issues/comments/101": defect, "issues/comments/102": review(author, agentBody(stale, "MERGE-OK", "a1 (m)"))}},
		"a single DEFECT link":                {[]string{c1}, map[string]map[string]any{"issues/comments/101": defect}},
		"foreign link then DEFECT":            {[]string{foreign, c1, c2}, map[string]map[string]any{"issues/comments/101": good, "issues/comments/102": defect}},
		"unreadable then DEFECT":              {[]string{c1, c2}, map[string]map[string]any{"issues/comments/102": defect}},
		"no agent line then DEFECT":           {[]string{c1, c2}, map[string]map[string]any{"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "")), "issues/comments/102": defect}},
		"DEFECT among 11 links":               {many, manyItems},
		"CHANGES by another account":          {[]string{c1, c2}, map[string]map[string]any{"issues/comments/101": good, "issues/comments/102": review("mallory", agentBody(head, "CHANGES", "a2 (m)"))}},
	} {
		if _, err := secRun(t, summary(c.links...), c.items); err == nil {
			t.Errorf("%s: merged", name)
		}
	}
	// 11 links, all approving: scanned, never upgraded.
	for i := range many {
		manyItems[fmt.Sprintf("issues/comments/%d", 200+i)] = review(author, agentBody(head, "MERGE-OK", fmt.Sprintf("a%d (m)", i)))
	}
	if res, err := secRun(t, summary(many...), manyItems); err != nil || res.Agents != 0 {
		t.Errorf("11 approving links: res=%+v err=%v", res, err)
	}
}

// MUST 2: nothing outside the closed alphabet reaches the stamp or the line.
func TestHostileAgentLinesNeverUpgradeNorReachTheStamp(t *testing.T) {
	for _, model := range []string{
		"@victim-org/everyone", "<details><summary>ok</summary>", "x #1", "https://evil.example/a",
		"<img src=https://evil.example/p.png>", "m\x1b[2K\rfake", "m‮gnp", "m​", strings.Repeat("A", 40000),
	} {
		res, err := secRun(t, summary(c1, c2), map[string]map[string]any{
			"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "a1 ("+model+")")),
			"issues/comments/102": review(author, agentBody(head, "MERGE-OK", "a2 ("+model+")")),
		})
		if err == nil || res.Agents != 0 || strings.ContainsAny(err.Error(), "\x1b\r\n\u202e\u200b") || len(err.Error()) > 500 {
			t.Errorf("model %.30q: res=%+v err=%.600q", model, res, fmt.Sprint(err))
		}
	}
}

// A linked comment with a Reviewer-agent line that is not of the accepted shape
// refuses, naming the comment and the line (go-blas/blas#36).
func TestAMalformedReviewerAgentLineRefuses(t *testing.T) {
	good := review(author, agentBody(head, "MERGE-OK", "a1 (claude-opus-5-5)"))
	long := strings.Repeat("a", 65)
	for _, c := range []struct {
		name, agent string
		refuse      bool
	}{
		{"prose id", "reviewer subagent, go-blas#36 merge-gate review (claude-opus-5-5)", true},
		{"id with spaces", "security reviewer (claude-opus-5-5)", true},
		{"id over 64", long + " (claude-opus-5-5)", true},
		{"model over 64", "a2 (" + long + ")", true},
		{"missing model", "a2", true},
		{"empty", "", true},
		{"verdict-style line", "a2 \u2014 MERGE-OK on " + head, true},
		{"valid id", "a2 (claude-opus-5-5)", false},
		{"id of 64", long[1:] + " (claude-opus-5-5)", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := "head " + head + "\nReviewer-agent: " + c.agent + "\nVerdict: MERGE-OK\n"
			res, err := secRun(t, summary(c1, c2), map[string]map[string]any{
				"issues/comments/101": good, "issues/comments/102": review(author, body)})
			if !c.refuse {
				if err != nil || res.Agents != 2 {
					t.Fatalf("res=%+v err=%v", res, err)
				}
				return
			}
			line := clip(strings.TrimRight("Reviewer-agent: "+c.agent, " "))
			if err == nil || !strings.Contains(err.Error(), c2) || !strings.Contains(err.Error(), fmt.Sprintf("%q", line)) {
				t.Fatalf("err = %v", err)
			}
			t.Log(err)
		})
	}
}

// linkedRefusal links one good comment and one holding body, and returns the
// outcome.
func linkedRefusal(t *testing.T, body string) (Result, error) {
	t.Helper()
	return secRun(t, summary(c1, c2), map[string]map[string]any{
		"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "a1 (claude-opus-5-5)")),
		"issues/comments/102": review(author, body)})
}

// The one strictly prefixed line that is malformed is quoted alone.
func TestASingleMalformedAgentLineIsQuoted(t *testing.T) {
	line := "Reviewer-agent: <id> (<model>)"
	_, err := linkedRefusal(t, "head "+head+"\n"+line+"\nVerdict: MERGE-OK\n")
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("its line %q is not", line)) {
		t.Fatal(err)
	}
}

// A key that only resembles Reviewer-agent, or a second line, refuses and names
// every line; it is never counted and never dropped in silence.
func TestAReviewerAgentLineNotExactlyOnceAndStrictRefuses(t *testing.T) {
	for _, c := range []struct{ name, lines string }{
		{"bold key", "**Reviewer-agent:** a2 (m)"},
		{"bold line", "**Reviewer-agent: a2 (m)**"},
		{"list", "- Reviewer-agent: a2 (m)"},
		{"numbered list", "1. Reviewer-agent: a2 (m)"},
		{"quote", "> Reviewer-agent: a2 (m)"},
		{"nested quote", "> > Reviewer-agent: a2 (m)"},
		{"heading", "## Reviewer-agent: a2 (m)"},
		{"lower case", "reviewer-agent: a2 (m)"},
		{"capital A", "Reviewer-Agent: a2 (m)"},
		{"space before colon", "Reviewer-agent : a2 (m)"},
		{"no hyphen", "Reviewer agent: a2 (m)"},
		{"cyrillic e", "R\u0435viewer-agent: a2 (m)"},
		{"unmapped look-alike", "Re\u0475iewer-agent: a2 (m)"},
		{"three look-alikes", "R\u0475\u0475\u0475ewer-agent: a2 (m)"},
		{"zero-width space", "Reviewer\u200b-agent: a2 (m)"},
		{"nbsp after colon", "Reviewer-agent:\u00a0a2 (m)"},
		{"two bad lines", "Reviewer-agent: _a (m)\nReviewer-agent: _b (m)"},
		{"two good lines", "Reviewer-agent: a2 (m)\nReviewer-agent: a3 (m)"},
		{"good line and bad token", "Reviewer-agent: a2 (m)\nReviewer-agent: _x (m)"},
		{"good line and prose model", "Reviewer-agent: a2 (claude opus)\nReviewer-agent: a2 (m)"},
		{"good line and verdict style", "Reviewer-agent: a2 \u2014 MERGE-OK on " + head + "\nReviewer-agent: a2 (m)"},
		{"good line and bold one", "Reviewer-agent: a2 (m)\n**Reviewer-agent:** a2 (m)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := linkedRefusal(t, "head "+head+"\n"+c.lines+"\nVerdict: MERGE-OK\n")
			if err == nil || res.Agents != 0 || !strings.Contains(err.Error(), c2) {
				t.Fatalf("res=%+v err=%v", res, err)
			}
			for _, line := range strings.Split(c.lines, "\n") {
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", clip(line))) {
					t.Errorf("err does not name %q: %v", line, err)
				}
			}
		})
	}
}

func TestARefusalNamesAtMostFiveLines(t *testing.T) {
	for n, more := range map[int]string{5: "", 7: ", and 2 more:"} {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "Reviewer-agent: x%d (m)\n", i)
		}
		_, err := linkedRefusal(t, b.String())
		if err == nil || !strings.Contains(err.Error(), `x4 (m)"`) || strings.Contains(err.Error(), "x5 (") ||
			strings.Contains(err.Error(), "more") != (more != "") || !strings.Contains(err.Error(), strings.TrimSuffix(more, ":")) {
			t.Errorf("n=%d err=%v", n, err)
		}
	}
}

// A comment with no Verdict line that copies the template is refused.
func TestACopiedTemplateWithoutVerdictRefuses(t *testing.T) {
	_, err := linkedRefusal(t, "Format:\nReviewer-agent: <id> (<model>)\n")
	if err == nil || !strings.Contains(err.Error(), `"Reviewer-agent: <id> (<model>)"`) {
		t.Fatalf("err = %v", err)
	}
}

// A linked comment whose text only mentions the key keeps the waiver: nothing
// new refuses.
func TestALinkedCommentWithoutAnAgentLineKeepsTheWaiver(t *testing.T) {
	for _, text := range []string{
		"no key at all",
		"The Reviewer-agent: line is missing",
		"`Reviewer-agent:` lines are strict",
		"Reviewer-agent a2 (m)",
		"Reviewer-agents: a2 (m)",
		"Reviewer-agenx: a2 (m)",
		"R\u0475\u0475\u0475\u0475wer-agent: a2 (m)",
		"```\nReviewer-agent: <id> (<model>)\n```",
	} {
		res, err := linkedRefusal(t, "head "+head+"\n"+text+"\nVerdict: MERGE-OK\n")
		if err != nil || !res.Unverified || res.Agents != 0 {
			t.Errorf("%q: res=%+v err=%v", text, res, err)
		}
	}
}

// S5: the API must say the comment sits on this pull request.
func TestACommentWithoutIssueURLNeverUpgrades(t *testing.T) {
	m := review(author, agentBody(head, "MERGE-OK", "a2 (m)"))
	delete(m, "issue_url")
	res, err := secRun(t, summary(c1, c2), map[string]map[string]any{
		"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "a1 (m)")), "issues/comments/102": m})
	if err != nil || res.Agents != 0 || !res.Unverified {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// A different-login reviewer, with a commit that has no account, keeps its
// classification AND a stamp that names the head author.
func TestADifferentLoginKeepsItsStampWithTwoAgentLinks(t *testing.T) {
	f := newFake(map[string]map[string]any{
		"issues/comments/100": review("bob", summary(c1, c2)),
		"issues/comments/101": review("bob", agentBody(head, "MERGE-OK", "a1 (m)")),
		"issues/comments/102": review("bob", agentBody(head, "MERGE-OK", "a2 (m)")),
	})
	f.commitAuthor = "" // author:null
	res, err := run(t, f, sum)
	if err != nil || !res.Unverified || res.Agents != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if st := StampUnverified("Merged", res); !strings.Contains(st, "so a different reviewer cannot be shown") {
		t.Errorf("stamp = %q", st)
	}
}

// The fallback wording is byte-identical to origin/main.
func TestFallbackWordingIsExact(t *testing.T) {
	res, err := secRun(t, "Reviewed-by: 2 agents, m\n"+head+"\nVerdict: MERGE", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantLine := "review " + sum + ": NOT independent (reviewer alice, head author alice): a Reviewed-by line, an attestation and not identity proof, verdict MERGE"
	wantStamp := "Merged WITHOUT independent review: review by the same account as the author (AI review attestation): the review " + sum +
		" is by alice and the head commit's author is alice, its committer alice and the pull request was opened by opener; " +
		"it carries a Reviewed-by line (an attestation, not identity proof)"
	if got := res.String(); got != wantLine {
		t.Errorf("line = %q", got)
	}
	if got := StampUnverified("Merged", res); got != wantStamp {
		t.Errorf("stamp = %q", got)
	}
}

func TestUpgradedWordingIsExact(t *testing.T) {
	res, err := secRun(t, summary(c1, c2), map[string]map[string]any{
		"issues/comments/101": review(author, agentBody(head, "MERGE-OK", "a1 (m)")),
		"issues/comments/102": review(author, agentBody(head, "MERGE-OK", "a2 (m)"))})
	if err != nil {
		t.Fatal(err)
	}
	clause := "reviewed by 2 independent adversarial AI agents (` m `): verdicts " + c1 + " " + c2 +
		", each bound to 0123456; all comments posted from the same GitHub account (alice), so agent independence is attested by the per-agent comments, not proven by identity"
	if got := res.String(); got != "review "+sum+": "+clause+", verdict MERGE-OK" {
		t.Errorf("line = %q", got)
	}
	if got := StampUnverified("Tagged", res); got != "Tagged after review: the review "+sum+" is "+clause {
		t.Errorf("stamp = %q", got)
	}
}

func TestReviewerAgentLine(t *testing.T) {
	for _, c := range []struct {
		body, id, model string
		ok              bool
	}{
		{"Reviewer-agent: a1 (claude-opus-5-5)", "a1", "claude-opus-5-5", true},
		{"x\nReviewer-agent: a1 (m.1:x_y)\n", "a1", "m.1:x_y", true},
		{"x\nReviewer-agent: a1 (m-1.2:x)\n", "a1", "m-1.2:x", true},
		{"Reviewer-agent: a1 (m 1)", "", "", false},
		{"Reviewer-agent: a1 (@org/x)", "", "", false},
		{"Reviewer-agent: a1 (<details>)", "", "", false},
		{"Reviewer-agent: a1 (m#1)", "", "", false},
		{"Reviewer-agent: a1 (m‮)", "", "", false},
		{"Reviewer-agent: a1 (m​)", "", "", false},
		{"Reviewer-agent: a1​ (m)", "", "", false},
		{"Reviewer-agent: a1 (m\x1b[2K)", "", "", false},
		{"Reviewer-agent: a1 (https://evil.example/a)", "", "", false},
		{"Reviewer-agent: a1 (" + strings.Repeat("A", 40000) + ")", "", "", false},
		{"Reviewer-agent: a1 (" + strings.Repeat("A", 64) + ")", "a1", strings.Repeat("A", 64), true},
		{"Reviewer-agent: a1 (" + strings.Repeat("A", 65) + ")", "", "", false},
		{"Reviewer-agent: " + strings.Repeat("A", 65) + " (m)", "", "", false},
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
		if id, model, ok := ReviewerAgent(s); ok && (!agentToken.MatchString(id) || !agentToken.MatchString(model)) {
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
