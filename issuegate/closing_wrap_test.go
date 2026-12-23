package issuegate

import "testing"

// A negation is read across the lines of one paragraph or list item, because a
// paragraph reflowed to 80 columns moves it to the end of the line above, and
// not across a blank line or into the next list item.
func TestClosingsNegationReadAcrossWrappedLines(t *testing.T) {
	cases := []struct {
		name, text string
		negated    bool
	}{
		{"wrapped", "This change does not\nfix #17", true},
		{"wrapped quote", "> This change does not\n> fix #17", true},
		{"wrapped in an item", "- This change does not\n  fix #17", true},
		{"wrapped across three lines", "It does\nnot really\nfix #17", true},
		{"blank line ends it", "This change does not\n\nfix #17", false},
		{"next item", "- we do not\n- fix #17", false},
		{"heading", "## does not\nfix #17", false},
		{"sentence ends it", "This does not work.\nfix #17", false},
		{"nothing", "Nothing here closes #17", true},
		{"none of", "None of these commits fix #17", true},
		{"neither", "Neither fixes #17", true},
		{"however", "This does not, however, fix #17", true},
		{"not a denial of the keyword", "This is not a bug, and fixes #17", false},
		// Ordinary prose on the line above is not a negation of the keyword below.
		{"prose line above", "Does not change the API\nFixes #5", false},
		{"prose item above", "- does not need a migration\nFixes #5", false},
		{"prose Not above", "Not a breaking change\nCloses #5", false},
		// A common PR-template shape: a label clause, or a short line opening with the negation.
		{"label none", "Breaking changes: none\nCloses #5", false},
		{"label none docs", "Docs: none\nFixes #5", false},
		{"label nothing", "Breaking changes: nothing\nCloses #5", false},
		{"label none in an item", "- Docs: none\nFixes #5", false},
		{"label not needed", "Migration: not needed\nFixes #5", false},
		{"short Not line", "Not breaking\nCloses #5", false},
		{"Tests: not run", "Tests: not run\nCloses #5", false},
		{"checkbox Not line", "- [ ] Not breaking\nCloses #5", false},
		{"bullet Not line", "- Not breaking\nCloses #5", false},
		{"numbered Not line", "1. Not breaking\nCloses #5", false},
		{"checked box Not line", "- [x] Not breaking\nCloses #5", false},
		{"dash is not a label separator", "Breaking changes - none\nCloses #5", true},
		{"dash sentence", "I tried everything - nothing\nfixes #5", true},
		{"short dash sentence", "We tried - nothing\nfixes #5", true},
		{"em dash sentence", "Tried — nothing\ncloses #5", true},
		{"dash Fix none", "Fix - none\ncloses #5", true},
		{"never properly", "Never properly\nfixes #5", true},
		{"cannot honestly", "Cannot honestly\nfix #5", true},
		{"nothing here", "Nothing here\ncloses #5", true},
		{"never properly after a sentence", "Tested on Linux. Never properly\nfixes #5", true},
		{"one word after a mid-line negation still carries", "This does not apply\nCloses #5", true},
		{"one word after a mid-line negation still carries, in a list", "- It does not apply\nFixes #5", true},
		// ... while a sentence still running across the break still denies.
		{"wrapped really", "This does not\nreally fix #5", true},
		{"wrapped PR", "This PR does not\nclose #5", true},
		{"wrapped plain", "This does not\nfix #5", true},
		{"bare Not", "Not\nfix #5", true},
		{"bare Nothing", "Nothing\nfixes #5", true},
		{"Not then hedge", "Not really\nfix #5", true},
		{"Not yet", "Not yet\nfix #5", true},
		{"label then bare not", "Docs: not\nfix #5", true},
		{"label then not yet", "Docs: not yet\nfix #5", true},
		{"label then sentence", "Note: this does not\nfix #5", true},
		{"however then wrapped", "This does not, however,\nfix #17", true},
		{"however then one word", "This does not, however, really\nfix #17", true},
		// Spaces and markup that are not ASCII blanks.
		{"no-break space", "does not\u00a0fix #17", true},
		{"no-break space at the wrap", "This does not\u00a0\nfix #17", true},
		{"html around the negation", "<b>not</b> fixes #17", true},
		{"apostrophe-less", "This doesnt fix #17", true},
		{"dont", "We dont close #17", true},
		// The window is three words: at the bound it denies, past it it does not.
		{"3 words between", "It does not really want to fix #17", true},
		{"4 words between", "It does not really want to ever fix #17", false},
		{"0 words between", "It does not fix #17", true},
	}
	for _, c := range cases {
		cl, fs := Closings(body(c.text), repo)
		got := len(fs) == 1 && fs[0].Negated
		if got != c.negated {
			t.Errorf("%s: negated = %v, want %v (findings %+v)", c.name, got, c.negated, fs)
		}
		if !c.negated && (len(fs) != 0 || len(cl) != 1) {
			t.Errorf("%s: want one plain close, got closes %+v findings %+v", c.name, cl, fs)
		}
	}
}

// Where it is in doubt whether GitHub reads a keyword, the keyword is read: a
// fence or a comment that never closes hides nothing, one that closes does.
func TestClosingsUnclosedFenceAndCommentHideNothing(t *testing.T) {
	cases := []struct {
		name, text string
		closes     int
	}{
		{"unclosed fence", "an example:\n```\nCloses #1", 1},
		{"unclosed tilde fence", "~~~\nCloses #1", 1},
		{"closed fence", "```\nCloses #1\n```", 0},
		{"unclosed comment", "<!-- Closes #1", 1},
		{"closed comment", "<!-- Closes #1 -->", 0},
		{"code span", "`Closes #1`", 0},
	}
	for _, c := range cases {
		cl, _ := Closings(body(c.text), repo)
		if len(cl) != c.closes {
			t.Errorf("%s: closes = %+v, want %d", c.name, cl, c.closes)
		}
	}
}

// "Refs #1, #2" leaves #2 open as well as #1 (the list is one disposition), so a
// commit that closes #2 contradicts it; "Fixes #1, #2" says nothing of the sort.
func TestClosingsJoinedIssueListKeepsTheDisposition(t *testing.T) {
	refs := []Source{
		{Where: "body", Text: "Refs #1, #2"},
		{Where: "commit aaaaaaa", Text: "Fixes #2"},
	}
	if _, fs := Closings(refs, repo); len(fs) != 1 || fs[0].Ref.Number != 2 {
		t.Fatalf("Refs #1, #2 with Fixes #2: findings %+v, want one for #2", fs)
	}
	fixes := []Source{
		{Where: "body", Text: "Fixes #1, #2"},
		{Where: "commit aaaaaaa", Text: "Fixes #2"},
	}
	if _, fs := Closings(fixes, repo); len(fs) != 0 {
		t.Fatalf("Fixes #1, #2 with Fixes #2: findings %+v, want none", fs)
	}
}

// A source whose only keyword is negated still reports the reference in closes:
// GitHub closes it all the same.
func TestClosingsNegatedOnlyStillCloses(t *testing.T) {
	cl, fs := Closings(body("This does not fix #12"), repo)
	if len(fs) != 1 || !fs[0].Negated {
		t.Fatalf("findings %+v", fs)
	}
	if len(cl) != 1 || cl[0].Ref.Number != 12 {
		t.Fatalf("closes %+v, want #12", cl)
	}
}

// The title or body says Closes; one commit says Refs, another says Closes.
func TestClosingsBodyClosesWhileCommitsDisagreePasses(t *testing.T) {
	srcs := []Source{
		{Where: "body", Text: "Closes #1"},
		{Where: "commit aaaaaaa", Text: "Refs #1"},
		{Where: "commit bbbbbbb", Text: "Closes #1"},
	}
	if cl, fs := Closings(srcs, repo); len(fs) != 0 || len(cl) != 1 {
		t.Fatalf("closes %+v findings %+v", cl, fs)
	}
	// With nothing but the commits, the disagreement stays refused.
	if _, fs := Closings(srcs[1:], repo); len(fs) != 1 {
		t.Fatalf("findings %+v", fs)
	}
	// And a body that itself says it stays open stays a refusal.
	srcs[0].Text = "Closes #1\n\n#1 stays open"
	if _, fs := Closings(srcs, repo); len(fs) != 1 {
		t.Fatalf("findings %+v", fs)
	}
}
