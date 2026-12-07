package reviewgate

import (
	"strings"
	"testing"
)

// The head SHA of go-binfmt/metallib#2, whose comment ghmerge v0.89.0 refused.
const metallibHead = "a7d7fd0bcaab54002e7afb2c1279a99bbd78fd3b"

func TestVerdictBoundToAHeadSHA(t *testing.T) {
	other := "b7d7fd0bcaab54002e7afb2c1279a99bbd78fd3b"
	for _, c := range []struct {
		name   string
		body   string
		word   string
		errHas []string // all must appear in the refusal; none = accepted
	}{
		// (a) the bound form
		{"bound to the head, no space", "Verdict:MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"bound to the head, space", "Verdict: SOUND at " + metallibHead, "SOUND", nil},
		{"bound to the head, bold", "**Verdict:** APPROVE at " + metallibHead, "APPROVE", nil},
		{"bound to another sha", "Verdict: MERGE-OK at " + other, "", []string{other, metallibHead}},
		{"bound to a prefix", "Verdict: MERGE-OK at " + metallibHead[:12], "", []string{metallibHead[:12], metallibHead}},
		{"bound to a prefix of 39", "Verdict:MERGE-OK at " + metallibHead[:39], "", []string{metallibHead[:39], metallibHead}},
		{"blocking word bound to the head", "Verdict: DEFECT at " + metallibHead, "", []string{"DEFECT"}},
		{"double space is not the form", "Verdict: MERGE-OK  at " + metallibHead, "", []string{"is not one of"}},
		// (b) several lines
		{"two equal bound lines", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict:MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"words disagree", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict: SOUND at " + metallibHead, "",
			[]string{"Verdict:MERGE-OK at " + metallibHead, "Verdict:SOUND at " + metallibHead}},
		{"shas disagree, one is not the head", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict: MERGE-OK at " + other, "", []string{other, metallibHead}},
		{"bare then bound, same word", "Verdict: MERGE-OK\nVerdict: MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"bare words disagree", "Verdict: MERGE\nVerdict: APPROVE", "", []string{"disagree", "Verdict:MERGE", "Verdict:APPROVE"}},
		// the metallib comment: the incident's two lines
		{"metallib comment", "Reviewed " + metallibHead + ".\n\nVerdict:MERGE-OK at " + metallibHead + "\n\nVerdict: MERGE-OK", "MERGE-OK", nil},
		// (c) bare verdicts as before
		{"bare", "Verdict: MERGE-OK", "MERGE-OK", nil},
		{"bare no space", "Verdict:SOUND", "SOUND", nil},
		{"bare padded", "  Verdict:   SOUND \t", "SOUND", nil},
		{"bare unknown word", "Verdict: MERGE after fixes", "", []string{"is not one of"}},
		{"none", "no verdict here", "", []string{"holds no line"}},
		// bounds
		{"a long line under the cap is quoted clipped", "Verdict: " + strings.Repeat("B", 900), "", []string{"is not one of", "..."}},
		{"a line too long", "Verdict: MERGE-OK\nVerdict: " + strings.Repeat("A", 5000), "", []string{tooLong}},
		{"too many lines", "Verdict: MERGE-OK\n" + strings.Repeat("x\n", maxVerdictLines) + "Verdict: DEFECT", "", []string{tooMany}},
	} {
		t.Run(c.name, func(t *testing.T) {
			word, err := verdict(c.body, metallibHead)
			if len(c.errHas) == 0 {
				if err != nil || word != c.word {
					t.Fatalf("word %q err %v, want %q", word, err, c.word)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted %q, want refusal naming %v", word, c.errHas)
			}
			if len(err.Error()) > 400 {
				t.Errorf("refusal of %d bytes quotes untrusted text unbounded", len(err.Error()))
			}
			for _, s := range c.errHas {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("refusal %q lacks %q", err, s)
				}
			}
		})
	}
}

// The whole path: the metallib comment through Check, on a head the fake serves.
func TestCheckAcceptsTheMetallibShapedComment(t *testing.T) {
	body := "Reviewed " + head + "\nVerdict:MERGE-OK at " + head + "\nVerdict: MERGE-OK"
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
	if res, err := run(t, f, rv); err != nil || res.Word != "MERGE-OK" {
		t.Fatalf("res %+v err %v", res, err)
	}
	stale := strings.Repeat("c", 40)
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body+"\nVerdict: MERGE-OK at "+stale)})
	if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), stale) || !strings.Contains(err.Error(), head) {
		t.Fatalf("err = %v", err)
	}
}

func FuzzVerdict(f *testing.F) {
	for _, s := range []string{
		"Verdict: MERGE-OK", "Verdict:SOUND at " + metallibHead, "Verdict: MERGE at abc", "Verdict: A\nVerdict: B",
		"```\nVerdict: DEFECT\n```", "<!-- Verdict: SOUND", "Verdict: " + strings.Repeat("A", 3000), "\x00\xff Verdict:",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		word, err := verdict(s, metallibHead)
		if err == nil && !approving[word] {
			t.Fatalf("accepted %q for %q", word, s)
		}
		_ = onlyDefect(s)
	})
}
