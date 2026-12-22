package issuegate

// This file answers a different question from Parse. Parse asks "did the author
// state a disposition for every issue they mention" (Closes or Refs, one gate,
// one body). Closings asks "what will GitHub CLOSE when this lands, and do the
// texts agree about it": it reads every text GitHub reads -- the pull request's
// title and body and each commit message that reaches the default branch -- and
// finds the two shapes that closed an issue the author meant to leave open.
//
// Bibliography, opened 2026-12-20: GitHub Docs, "Linking a pull request to an
// issue". It lists the keywords (close, closes, closed, fix, fixes, fixed,
// resolve, resolves, resolved), the syntax (`KEYWORD #N`, `KEYWORD OWNER/REPO#N`,
// "use full syntax for each issue"), that the keyword may be followed by a
// colon or be in uppercase, and that keywords count "in the pull request's
// description or in a commit message". It says nothing about negation, which is
// the point: GitHub matches the keyword and the reference and never reads the
// sentence ("It does not fix #17" closed #17, 2026-10-22 and three times since;
// see README, "Closing keywords that say the opposite").
//
// ⛔ WHAT THIS DOES NOT DO, and cannot: a closing keyword whose sentence is a
// plain statement about the future ("a real LSODA, which closes #14") is
// byte-for-byte what an honest `Closes #14` looks like. Nothing in the text
// tells them apart, so it is not guessed: that line passes, and closes the
// issue (go-numerics/integrate#19, 2026-11-12). The gate catches a keyword that
// its own sentence denies, and an issue that two texts disagree about.
//
// ASSUMPTION, not a fact the docs state: that GitHub does not link from fenced
// code, inline code or HTML comments. The page is silent on it (see
// [CrossRepoCloses], which therefore reads everything). Here the assumption is
// used in one direction only, to NOT refuse a quotation, and where it is in
// doubt the keyword is read: a fence or a comment that is never closed hides
// nothing ([stripClosed]). Quotes are kept and an issue URL becomes
// owner/repo#N. References are `#N`, `GH-N`, `owner/repo#N` and the URL; the
// right boundary is open (`#418's` is #418).
//
// WHAT IS REFUSED, exactly (README, "Closing keywords that say the opposite"):
//
//  1. a closing keyword denied by its own sentence, anywhere;
//  2. one text closing an issue while another text, or another line, says it
//     stays open (`Refs #N`, "#N stays open") -- except that an earlier commit
//     saying `Refs #N` under a title or body that closes it passes;
//  3. a commit closing an issue against a title or body that SAYS it stays open,
//     or against another commit that says so.
//
// What is NOT refused: a commit closing an issue that the title and the body do
// not mention at all, or mention bare (`#N`). That is the shape of an intended
// close as often as of an accident (measured on 180 merged pull requests, two
// such commits were quotations and none was a contradiction beyond the three
// refused), so it is reported by the closes report and not refused: go-gitsafe/
// gitsafe#119 asks for more than this gate does.

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Source is one text GitHub reads for closing keywords. Where names it for a
// person: "body", "title", "commit 3f2a9c1".
type Source struct {
	Where string
	Text  string
}

// Closing is an issue a text closes, as GitHub will read it.
type Closing struct {
	Ref   Ref
	Where string
}

// Finding is an issue that texts close and say, in the same breath, stays open.
type Finding struct {
	Ref Ref
	// Negated: the closing keyword is denied by its OWN sentence ("does not
	// close #2"). Otherwise the finding is a CONTRADICTION: one text closes the
	// issue and another text, or another line, says it stays open.
	Negated  bool
	Where    string // the source holding the closing keyword
	Sentence string // that line, as read (code removed), clipped
	// OtherWhere and OtherSentence are the text that says the issue stays open,
	// for a contradiction.
	OtherWhere    string
	OtherSentence string
}

type mkind int

const (
	mClose mkind = iota
	mNegated
	mStays // Refs, or a phrase saying it stays open
)

type mention struct {
	key      string
	ref      Ref
	kind     mkind
	where    string
	sentence string
}

var (
	ghForm = regexp.MustCompile(`(?i)(^|[^\w/#&.-])GH-(\d{1,9})\b`)
	// A negation within three words of the keyword, in its own sentence (and
	// "however," between commas counts as no word: "does not, however, fix").
	// ⛔ Still missed: four or more words between the negation and the keyword,
	// "no commit closes", a negation that follows ("fix #3 is not intended"),
	// and any other language.
	negation = regexp.MustCompile(`(?i)(\bnot\b|n['’]t\b|\bcannot\b|\bnever\b|\bno\s+longer\b|\bnothing\b|\bnone\b|\bneither\b|\b(?:doesnt|dont|didnt|isnt|wont)\b)(?:(?:\s+[A-Za-z'’]+|,\s*however,?)){0,3}\s*$`)
	// A line that opens a block of its own: a negation does not carry over it.
	blockStart = regexp.MustCompile(`^\s*(?:[-*+]\s|\d{1,9}[.)]\s|#{1,6}\s|>?\s*$)`)
	heading    = regexp.MustCompile(`^\s*#{1,6}\s`)
	// The fence and the comment, but only when they CLOSE: one that never does
	// hides nothing from this reader.
	closedFence   = regexp.MustCompile("(?s)(```|~~~).*?(```|~~~)")
	closedComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	// "not only fixes #5 but" is an emphasis, not a denial.
	notOnly = regexp.MustCompile(`(?i)\bnot\s+(?:only|just|merely|simply)\b`)
	// A word after a negation that leaves the sentence running: "Not really\nfix #5".
	hedge = regexp.MustCompile(`(?i)^(?:really|actually|quite|necessarily|yet|always|fully|entirely|completely|exactly|even|going|supposed)$`)
	// The task-list marker of a checklist line: "[ ] Not breaking".
	// A list bullet may precede it; both are markers, not words of the clause.
	taskMarker = regexp.MustCompile(`^(?:(?:[-*+]|\d{1,9}[.)])(?:\s+|$))?(?:\[[ xX]\](?:\s+|$))?`)
	// What says an issue stays open, after and before its reference.
	staysAfter  = regexp.MustCompile(`(?i)^[\s*_)\]]*(?:\([^)]*\)\s*)?(?:(?:is|are|will|stays?|remains?|remained|should|must|keeps?|kept|left)\s+)*(?:still\s+)?(?:open\b|unresolved\b|not\s+(?:closed|resolved|fixed)\b|unclosed\b)`)
	staysBefore = regexp.MustCompile(`(?i)\b(?:keeps?|keeping|kept|leaves?|leaving|left)\s+(?:issue\s+)?$`)
	staysAfter2 = regexp.MustCompile(`(?i)^[\s*_)\]]*(?:open\b|unresolved\b)`)
)

// maxSentence bounds a quoted sentence: the text is untrusted and ends up in a
// terminal and in an error message.
const maxSentence = 160

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxSentence {
		s = string(r[:maxSentence]) + "…"
	}
	return s
}

// htmlTag is a tag whose words are still read: `<b>not</b> fixes` is a denial.
var htmlTag = regexp.MustCompile(`<[^<>]{1,40}>`)

// plainWords reduces a stretch of text to the words a negation is read from:
// emphasis marks and tags go, and every Unicode space (a no-break space
// included, which Go's \s does not match) becomes one ASCII space.
func plainWords(s string) string {
	s = htmlTag.ReplaceAllString(s, " ")
	s = strings.NewReplacer("*", "", "_", "", "~", "").Replace(s)
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) && r != '\n' {
			return ' '
		}
		return r
	}, s)
}

// proseBeforeBreak reports that the negation word ending at pre[wordEnd] belongs to a line of
// its own that merely sits above the keyword's line: "Does not change the
// API" and then "Fixes #5". A reflowed sentence leaves the negation at (or one
// word from) the end of the line above; more words after it, before the line
// break, mean a complete clause of ordinary prose.
//
// A short line that opens with the negation, or with a label ("Docs: none",
// "Migration: not needed", "Not breaking"), is a clause of its own too: the
// negation is its first word and at most one word follows it. A hedge after the
// negation ("Not really", "not yet") or a bare "not" at the end of a line is a
// sentence still running, and carries over.
func proseBeforeBreak(pre string, wordStart, wordEnd, leadLen int) bool {
	if wordEnd > leadLen {
		return false
	}
	rest := strings.Fields(strings.ReplaceAll(pre[wordEnd:leadLen], ",", " "))
	if len(rest) > 0 && strings.EqualFold(rest[0], "however") {
		rest = rest[1:]
	}
	if len(rest) > 1 {
		return true
	}
	raw := pre[:wordStart]
	before := strings.TrimSpace(taskMarker.ReplaceAllString(strings.TrimSpace(raw), ""))
	labelled := strings.HasSuffix(before, ":") ||
		strings.HasSuffix(raw, " - ") || strings.HasSuffix(raw, " — ") || strings.HasSuffix(raw, " – ")
	if before != "" && !labelled {
		return false
	}
	w := strings.ToLower(pre[wordStart:wordEnd])
	if len(rest) == 0 {
		// "Docs: none" ends its clause; "Docs: not" does not.
		return labelled && (w == "none" || w == "nothing")
	}
	// Only "not" opens a template clause ("Not breaking", "Tests: not run");
	// "Never properly" and "Nothing here" are a sentence broken across lines.
	return w == "not" && !hedge.MatchString(rest[0])
}

// wrappedLead is the text of the lines above lines[li] that the same paragraph
// or list item carries, each reduced to its words, ending in a space. It stops
// at a blank line, at the line that opens a list item or a heading, and so never
// carries a negation into the next item.
func wrappedLead(lines []string, li int) string {
	lead := ""
	for j := li; j > 0; j-- {
		if blockStart.MatchString(lines[j]) || heading.MatchString(lines[j-1]) || strings.TrimSpace(strings.TrimLeft(lines[j-1], "> ")) == "" {
			break
		}
		lead = strings.TrimLeft(lines[j-1], "> \t") + " " + lead
	}
	return lead
}

// stripClosed is [Strip] except that a fence or an HTML comment that is never
// closed hides nothing: where it is in doubt whether GitHub reads a keyword,
// this reader reads it.
func stripClosed(body string) string {
	body = closedFence.ReplaceAllString(body, "\n")
	body = closedComment.ReplaceAllString(body, " ")
	body = stripCodeSpans(body)
	body = issueURL.ReplaceAllString(body, "$1#$2")
	return anyURL.ReplaceAllString(body, " ")
}

// readMentions returns, in order, what one text says about each reference.
func readMentions(where, text, repo string) []mention {
	var out []mention
	stripped := stripClosed(text)
	stripped = ghForm.ReplaceAllString(stripped, "${1}#$2")
	lines := strings.Split(stripped, "\n")
	for li, line := range lines {
		// The words before the line, in its paragraph or list item: a negation
		// that a wrapped line left at the end of the one above still denies this
		// keyword. A blank line, a list item and a heading end it.
		lead := wrappedLead(lines, li)
		prev, prevStays := -1, false
		for _, m := range ref.FindAllStringSubmatchIndex(line, -1) {
			start, end := m[2], m[1]
			r := repo
			if m[3] > m[2] {
				r = line[m[2]:m[3]]
			}
			n := 0
			for _, c := range line[m[4]:m[5]] {
				n = n*10 + int(c-'0')
			}
			if n <= 0 {
				continue
			}
			mn := mention{key: strings.ToLower(r) + "#" + strconv.Itoa(n), where: where, sentence: clip(line)}
			mn.ref = Ref{Repo: r, Number: n}
			found, stays := false, false
			if km := keyword.FindStringSubmatchIndex(line[:start]); km != nil {
				word := strings.ToLower(line[km[2]:km[3]])
				if strings.HasPrefix(word, "ref") {
					found, stays = true, true
				} else {
					found = true
					mn.ref.Kind = Closes
					pre := plainWords(line[:km[2]])
					leadLen := 0
					if lead != "" {
						lead := plainWords(lead)
						pre = lead + strings.TrimLeft(pre, "> \t")
						leadLen = len(lead)
					}
					i := strings.LastIndexAny(pre, ".;!?")
					pre = pre[i+1:]
					leadLen = max(0, leadLen-(i+1))
					if loc := negation.FindStringSubmatchIndex(pre); loc != nil && !notOnly.MatchString(pre[loc[0]:]) &&
						!proseBeforeBreak(pre, loc[2], loc[3], leadLen) {
						mn.kind = mNegated
					}
				}
			} else if prev >= 0 && prevStays && joiner.MatchString(line[prev:start]) {
				found, stays = true, true
			}
			if !found && (staysAfter.MatchString(line[end:]) || staysAfter2.MatchString(line[end:]) || staysBefore.MatchString(line[:start])) {
				found, stays = true, true
			}
			prev, prevStays = end, stays
			if found {
				if stays {
					mn.kind = mStays
					mn.ref.Kind = Refs
				}
				out = append(out, mn)
			}
		}
	}
	return out
}

// Closings reads every source and returns the issues GitHub will close from
// them, and the findings: an issue whose closing keyword is denied by its own
// sentence, or that one text closes while another (or another line) says it
// stays open. repo is the pull request's own repository, for a bare `#N`.
//
// A reference is the same issue whatever its spelling (`#5`, `GH-5`,
// `owner/repo#5`, the URL), compared without regard to case. Findings come in
// order of first appearance, one per issue.
func Closings(srcs []Source, repo string) ([]Closing, []Finding) {
	var all []mention
	for _, s := range srcs {
		all = append(all, readMentions(s.Where, s.Text, repo)...)
	}
	var order []string
	byKey := map[string][]mention{}
	for _, m := range all {
		if _, ok := byKey[m.key]; !ok {
			order = append(order, m.key)
		}
		byKey[m.key] = append(byKey[m.key], m)
	}
	var closes []Closing
	var findings []Finding
	for _, k := range order {
		ms := byKey[k]
		var closing, negated *mention
		for i := range ms {
			switch ms[i].kind {
			case mNegated:
				if negated == nil {
					negated = &ms[i]
				}
			case mClose:
				if closing == nil {
					closing = &ms[i]
				}
			}
		}
		// A pair (closes, stays open) is a contradiction, except one: an earlier
		// commit saying `Refs #N` while the title or body closes it is the normal
		// life of a branch, and the close is the author's last word. The opposite
		// -- a commit closes, the title or body does not -- is the incident, and
		// so is a commit against a commit.
		//
		// And when the title or body closes it, the author has said what they
		// want: commits that disagree among themselves (`Refs #N` here, `Closes
		// #N` there) are the same normal life of a branch, and pass.
		authorCloses := false
		for i := range ms {
			if ms[i].kind == mClose && !strings.HasPrefix(ms[i].where, "commit ") {
				authorCloses = true
			}
		}
		var clash, stays *mention
		for i := range ms {
			if ms[i].kind != mClose {
				continue
			}
			for j := range ms {
				if ms[j].kind != mStays {
					continue
				}
				if strings.HasPrefix(ms[j].where, "commit ") && authorCloses {
					continue
				}
				if clash == nil {
					clash, stays = &ms[i], &ms[j]
				}
			}
		}
		switch {
		case negated != nil:
			findings = append(findings, Finding{Ref: negated.ref, Negated: true, Where: negated.where, Sentence: negated.sentence})
		case clash != nil:
			findings = append(findings, Finding{Ref: clash.ref, Where: clash.where, Sentence: clash.sentence,
				OtherWhere: stays.where, OtherSentence: stays.sentence})
		}
		first := closing
		if first == nil {
			first = negated
		}
		if first != nil {
			closes = append(closes, Closing{Ref: first.ref, Where: first.where})
		}
	}
	return closes, findings
}
