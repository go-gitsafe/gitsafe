package issuegate

import (
	"strings"
	"testing"
)

const repo = "o/r"

func body(s string) []Source { return []Source{{Where: "body", Text: s}} }

// The sentences below are the real ones that closed an issue their author said
// stays open. Each is quoted from the incident that recorded it.
func TestClosingsNegatedRealSentences(t *testing.T) {
	cases := []struct {
		name, text string
		issue      int
	}{
		{"rouge#18", "It does **not** fix #17 — the rule is transcribed from the gem.", 17},
		{"engine#421", "this does **NOT** fix #418's own visible symptom\n\nRefs go-webengine/engine#418", 418},
		{"ruby#924", "**1. This does not fix #916.**\n\nRefs #916", 916},
		{"ruby#951", "## What the derivation exposed, and did not fix: #950", 950},
		{"elfpatch#37", "Refs go-binfmt/elfpatch#2\n\nSo this does not close #2.", 2},
		{"contraction", "This doesn't close #3.", 3},
		{"never", "This will never resolve #4", 4},
	}
	for _, c := range cases {
		_, fs := Closings(body(c.text), repo)
		if len(fs) != 1 || fs[0].Ref.Number != c.issue {
			t.Errorf("%s: findings = %+v, want one for #%d", c.name, fs, c.issue)
			continue
		}
		if fs[0].Where != "body" || fs[0].Sentence == "" {
			t.Errorf("%s: finding does not name its source and sentence: %+v", c.name, fs[0])
		}
	}
}

func TestClosingsNegatedWithoutRefs(t *testing.T) {
	_, fs := Closings(body("It does not fix #17"), repo)
	if len(fs) != 1 || !fs[0].Negated {
		t.Fatalf("want one negated finding, got %+v", fs)
	}
}

// fft#151: the body says Refs, a commit says Closes.
func TestClosingsCommitClosesBodyRefs(t *testing.T) {
	srcs := []Source{
		{Where: "body", Text: "Refs go-fft/fft#122"},
		{Where: "commit 3f2a9c1", Text: "plan: add the thing\n\nCloses #122"},
	}
	_, fs := Closings(srcs, "go-fft/fft")
	if len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
	f := fs[0]
	if f.Negated || f.Where != "commit 3f2a9c1" || f.OtherWhere != "body" || f.Ref.Number != 122 {
		t.Fatalf("finding = %+v", f)
	}
}

// The normal life of a branch: an early commit says Refs, the title or body
// closes at the end. The close is meant, and still happens.
func TestClosingsBodyClosesCommitRefsIsAllowed(t *testing.T) {
	for _, where := range []string{"body", "title"} {
		srcs := []Source{
			{Where: where, Text: "Closes #7"},
			{Where: "commit abcdef0", Text: "Refs #7"},
		}
		cl, fs := Closings(srcs, repo)
		if len(fs) != 0 || len(cl) != 1 || cl[0].Ref.Number != 7 {
			t.Fatalf("%s: closes = %+v findings = %+v", where, cl, fs)
		}
	}
}

// The mirror stays refused when a commit closes and ANOTHER commit says Refs,
// and when the body both closes and denies on another line.
func TestClosingsCommitAgainstCommitIsRefused(t *testing.T) {
	srcs := []Source{
		{Where: "commit aaaaaaa", Text: "Closes #7"},
		{Where: "commit bbbbbbb", Text: "Refs #7"},
	}
	if _, fs := Closings(srcs, repo); len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
	srcs = []Source{
		{Where: "body", Text: "Closes #7"},
		{Where: "commit bbbbbbb", Text: "Refs #7"},
		{Where: "body", Text: "#7 stays open"},
	}
	if _, fs := Closings(srcs, repo); len(fs) != 1 || fs[0].OtherWhere != "body" {
		t.Fatalf("findings = %+v", fs)
	}
}

// A negated keyword is refused wherever it is, whatever the other texts say.
func TestClosingsNegatedKeywordIsRefusedEverywhere(t *testing.T) {
	for _, where := range []string{"body", "title", "commit abcdef0"} {
		srcs := []Source{{Where: "body", Text: "Closes #7"}, {Where: where, Text: "This does not fix #7"}}
		if _, fs := Closings(srcs, repo); len(fs) != 1 || !fs[0].Negated {
			t.Fatalf("%s: findings = %+v", where, fs)
		}
	}
}

func TestClosingsStaysOpen(t *testing.T) {
	for _, s := range []string{
		"#5 stays open",
		"#5 remains open until the follow-up",
		"#5 is still open",
		"#5 is not closed by this",
		"This keeps #5 open",
		"leaves #5 open",
	} {
		srcs := []Source{{Where: "body", Text: s}, {Where: "commit abcdef0", Text: "Fixes #5"}}
		if _, fs := Closings(srcs, repo); len(fs) != 1 {
			t.Errorf("%q: findings = %+v", s, fs)
		}
	}
}

func TestClosingsSameLineContradiction(t *testing.T) {
	_, fs := Closings(body("Closes #5\nRefs #5"), repo)
	if len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
}

// Honest texts: nothing may be refused.
func TestClosingsHonestPass(t *testing.T) {
	cases := []string{
		"Closes #5",
		"closes: #5",
		"CLOSES #5",
		"Fixes o/r#5",
		"Fixes https://github.com/o/r/issues/5",
		"Fixes GH-5",
		"Refs #5",
		"Refs #5, #6 and #7",
		"Closes #5\nRefs #6",
		"Closes #5, closes #6",
		"#5 stays open, Refs #5",
		"`Closes #5` is the syntax",
		"```\nCloses #5\n```\nRefs #5",
		"<!-- Closes #5 -->\nRefs #5",
		"This not only fixes #5 but also tidies up",
		"Not just closes #5, also more",
		"Refs #5, closes #6",
		"Closes #5. Refs #6.",
		"We did not touch the parser. Fixes #5",
		"",
	}
	for _, c := range cases {
		if _, fs := Closings(body(c), repo); len(fs) != 0 {
			t.Errorf("%q refused: %+v", c, fs)
		}
	}
}

// Another repository's issue is another issue.
func TestClosingsKeyIsRepoAware(t *testing.T) {
	srcs := []Source{{Where: "body", Text: "Closes #5\nRefs x/y#5"}}
	if _, fs := Closings(srcs, repo); len(fs) != 0 {
		t.Fatalf("o/r#5 and x/y#5 are two issues: %+v", fs)
	}
	srcs = []Source{{Where: "body", Text: "Closes O/R#5\nRefs #5"}}
	if _, fs := Closings(srcs, repo); len(fs) != 1 {
		t.Fatalf("O/R#5 is o/r#5: %+v", fs)
	}
}

func TestClosingsListsWhatWillClose(t *testing.T) {
	srcs := []Source{
		{Where: "body", Text: "Closes #5\nRefs #6"},
		{Where: "commit abcdef0", Text: "Fixes #8\n\nResolves o2/r2#9"},
	}
	cl, fs := Closings(srcs, repo)
	if len(fs) != 0 {
		t.Fatalf("findings = %+v", fs)
	}
	var got []string
	for _, c := range cl {
		got = append(got, c.Ref.String()+"@"+c.Where)
	}
	want := "o/r#5@body o/r#8@commit abcdef0 o2/r2#9@commit abcdef0"
	if strings.Join(got, " ") != want {
		t.Fatalf("closes = %q, want %q", strings.Join(got, " "), want)
	}
}

// Known limit, stated in the README: a non-negated roadmap line is
// indistinguishable from a real close, so it passes and it closes.
func TestClosingsKnownLimitRoadmapLine(t *testing.T) {
	cl, fs := Closings(body("A real ODEPACK LSODA, which closes #14"), repo)
	if len(fs) != 0 || len(cl) != 1 || cl[0].Ref.Number != 14 {
		t.Fatalf("closes = %+v findings = %+v", cl, fs)
	}
}

func TestClosingsSentenceIsClipped(t *testing.T) {
	long := "does not fix #9 " + strings.Repeat("x ", 500)
	_, fs := Closings(body(long), repo)
	if len(fs) != 1 || len([]rune(fs[0].Sentence)) > maxSentence+1 {
		t.Fatalf("findings = %+v", fs)
	}
}

func FuzzClosings(f *testing.F) {
	for _, s := range []string{
		"It does **not** fix #17", "Closes #1\nRefs #1", "Fixes GH-9", "`Closes #1`",
		"closes https://github.com/o/r/issues/3", "not not not fixes #4", "Fixes #99999999999999999999",
	} {
		f.Add(s, "Refs #1")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		cl, fs := Closings([]Source{{Where: "body", Text: a}, {Where: "commit 1234567", Text: b}}, repo)
		for _, x := range cl {
			if x.Ref.Number <= 0 {
				t.Fatalf("bad number: %+v", x)
			}
		}
		for _, x := range fs {
			if x.Ref.Number <= 0 || len([]rune(x.Sentence)) > maxSentence+1 || len([]rune(x.OtherSentence)) > maxSentence+1 {
				t.Fatalf("bad finding: %+v", x)
			}
		}
	})
}
