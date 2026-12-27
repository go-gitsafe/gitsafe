package reviewgate

import (
	"fmt"
	"strings"
	"testing"
)

// The partition of what can vary in a Reviewer-agent line: what wraps the key,
// how its letters are written, and what follows it. Every one refuses beside a
// good comment and is named.
func TestEveryDisguisedReviewerAgentLineRefuses(t *testing.T) {
	for _, c := range []struct{ name, line string }{
		{"b tag", "<b>Reviewer-agent:</b> a2 (m)"},
		{"strong tag", "<strong>Reviewer-agent</strong>: a2 (m)"},
		{"tag with attribute", `<span title="x">Reviewer</span>-agent: a2 (m)`},
		{"entity", "Reviewer&#45;agent&colon; a2 (m)"},
		{"link", "[Reviewer-agent](x): a2 (m)"},
		{"partial link", "[Reviewer](x)-agent: a2 (m)"},
		{"partial reference link", "[Reviewer][x]-agent: a2 (m)"},
		{"task box", "- [x] Reviewer-agent: a2 (m)"},
		{"table row", "| Reviewer-agent | a2 (m) |"},
		{"wholly in backticks", "`Reviewer-agent: a2 (m)`"},
		{"bold in backticks", "**`Reviewer-agent: a2 (m)`**"},
		{"key in backticks, colon", "`Reviewer-agent`: a2 (m)"},
		{"key in backticks, value", "`Reviewer-agent:` a2 (m)"},
		{"full-width colon", "Reviewer-agent\uff1a a2 (m)"},
		{"ratio colon", "Reviewer-agent\u2236 a2 (m)"},
		{"em dash", "Reviewer-agent \u2014 a2 (m)"},
		{"no separator", "Reviewer-agent a2 (m)"},
		{"plural", "Reviewer-agents: a2 (m)"},
		{"id word", "Reviewer-agent id: a2 (m)"},
		{"mathematical bold", "\U0001d411\U0001d41e\U0001d42f\U0001d422\U0001d41e\U0001d430\U0001d41e\U0001d42b-\U0001d41a\U0001d420\U0001d41e\U0001d427\U0001d42d: a2 (m)"},
		{"first mathematical letter", "Reviewer-\U0001d400gent: a2 (m)"},
		{"last mathematical letter", "Reviewer-agen\U0001d69d: a2 (m)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := linkedRefusal(t, "head "+head+"\n"+c.line+"\nVerdict: MERGE-OK\n")
			if err == nil || res.Agents != 0 || !strings.Contains(err.Error(), c2) || !strings.Contains(err.Error(), fmt.Sprintf("%q", clip(c.line))) {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		})
	}
}

// Quoted, talked about or in code: not a Reviewer-agent line, and not counted.
func TestAQuotedOrMentionedKeyKeepsTheWaiver(t *testing.T) {
	for _, text := range []string{
		"> Reviewer-agent: a2 (m)",
		"> > **Reviewer-agent:** a2 (m)",
		"- > Reviewer-agent: a2 (m)",
		"    > Reviewer-agent: a2 (m)",
		"- item\n    > Reviewer-agent: a2 (m)",
		"`Reviewer-agent` is the key",
		"**`Reviewer-agent:`** lines are strict",
		"text\n\n    Reviewer-agent: a2 (m)",
		"- item\ntext\n    Reviewer-agent: a2 (m)",
		"- item\n    ```\n    Reviewer-agent: a2 (m)\n    ```",
		"Reviewer-agen\U0001d6a3: the last one is a z",
	} {
		res, err := linkedRefusal(t, "head "+head+"\n"+text+"\nVerdict: MERGE-OK\n")
		if err != nil || !res.Unverified || res.Agents != 0 {
			t.Errorf("%q: res=%+v err=%v", text, res, err)
		}
	}
}

// The Verdict parser never reads a quoted line, so this parser does not either:
// quoting an earlier header above one's own line is accepted.
func TestAQuotedReviewerAgentLineBesideAGoodOneIsAccepted(t *testing.T) {
	for _, quoted := range []string{"> Reviewer-agent: a1 (m)", "> > **Reviewer-agent:** a1 (m)", "1. > Reviewer-agent: a1 (m)"} {
		res, err := linkedRefusal(t, "head "+head+"\n"+quoted+"\n\nReviewer-agent: a2 (m)\nVerdict: MERGE-OK\n")
		if err != nil || res.Agents != 2 {
			t.Errorf("%q: res=%+v err=%v", quoted, res, err)
		}
	}
}

// Four spaces or a tab inside a list item is the item's text, not code.
func TestAnIndentedLineInAListItemRefuses(t *testing.T) {
	for _, lines := range []string{
		"- item\n    Reviewer-agent: a2 (m)",
		"1. item\n\n\tReviewer-agent: a2 (m)",
		"- item\n  more\n    Reviewer-agent: a2 (m)",
		"text\n  - item\n      Reviewer-agent: a2 (m)",
	} {
		res, err := linkedRefusal(t, "head "+head+"\n"+lines+"\nVerdict: MERGE-OK\n")
		if err == nil || res.Agents != 0 || !strings.Contains(err.Error(), `"- Reviewer-agent: a2 (m)" is not written exactly as`) {
			t.Errorf("%q: res=%+v err=%v", lines, res, err)
		}
	}
}

// An indented fence in a list item hides nothing that was visible without the
// list item reading.
func TestTheListItemReadingNeverHidesALine(t *testing.T) {
	const loose = "**Reviewer-agent:** a2 (m)"
	res, err := linkedRefusal(t, "head "+head+"\n- item\n    ```\n"+loose+"\nVerdict: MERGE-OK\n")
	if err == nil || res.Agents != 0 || !strings.Contains(err.Error(), fmt.Sprintf("%q", loose)) {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

// A citing summary's strict line is always among its bad lines, so the one-line
// wording is asserted on the function itself.
func TestLineCause(t *testing.T) {
	if got := lineCause([]string{"a"}); got != "it is not written exactly as" {
		t.Errorf("one line: %q", got)
	}
	if got := lineCause([]string{"a", "b"}); got != "want exactly one, written exactly as" {
		t.Errorf("two lines: %q", got)
	}
}

// The refusal says what is wrong: the shape of one line, or the number of lines.
func TestTheRefusalNamesTheRealCause(t *testing.T) {
	for lines, cause := range map[string]string{
		"**Reviewer-agent:** a2 (m)":                       "line \"**Reviewer-agent:** a2 (m)\" is not written exactly as",
		"Reviewer-agent: a2 (m)\nReviewer-agent: a3 (m)":   ": want exactly one, as",
		"Reviewer-agent: a2 (m)\n- Reviewer agent: a2 (m)": `"- Reviewer agent: a2 (m)": want exactly one`,
	} {
		_, err := linkedRefusal(t, "head "+head+"\n"+lines+"\nVerdict: MERGE-OK\n")
		if err == nil || !strings.Contains(err.Error(), cause) {
			t.Errorf("%q: err=%v", lines, err)
		}
	}
}

// A comment that would be skipped as superseded is checked first, and so is the
// citing summary whose identity supersedes it.
func TestSupersessionNeverSkipsABadAgentLine(t *testing.T) {
	const loose = "**Reviewer-agent:** a2 (m)"
	old := "old " + stale + "\nReviewer-agent: a1 (m)\n"
	for _, v := range []string{"Verdict: DEFECT", "Verdict: APPROVE\nReviewed-by: 1 agent(s), m\n\n**Verdict: APPROVE.** restated"} {
		body := old + v + "\n"
		f := func(sumBody, linked string) (Result, error) {
			return secRun(t, sumBody, map[string]map[string]any{"issues/comments/101": review(author, linked)})
		}
		if res, err := f(citing("a1 (m)"), body); err != nil || len(res.Superseded) != 1 {
			t.Fatalf("%q control: res=%+v err=%v", v, res, err)
		}
		for name, c := range map[string]struct{ sum, linked, where string }{
			"linked": {citing("a1 (m)"), body + loose + "\n", "linked review " + c1},
			"citing": {citing("a1 (m)") + loose + "\n", body, "cannot supersede " + c1},
		} {
			res, err := f(c.sum, c.linked)
			if err == nil || len(res.Superseded) != 0 || !strings.Contains(err.Error(), c.where) || !strings.Contains(err.Error(), fmt.Sprintf("%q", loose)) {
				t.Errorf("%q %s: res=%+v err=%v", v, name, res, err)
			}
		}
	}
}
