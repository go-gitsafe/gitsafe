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
// GitHub links from blockquotes and from full issue URLs and does NOT link
// from fenced code, inline code or HTML comments, so [Strip] is the right
// reader here (it keeps quotes, and turns an issue URL into owner/repo#N).
// References are `#N`, `GH-N`, `owner/repo#N` and the URL; the right boundary
// is open (`#418's` is #418).

import (
	"regexp"
	"strconv"
	"strings"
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
	// A negation within three words of the keyword, in its own sentence.
	negation = regexp.MustCompile(`(?i)(?:\bnot\b|n['’]t\b|\bcannot\b|\bnever\b|\bno\s+longer\b)(?:\s+[A-Za-z'’]+){0,3}\s*$`)
	// "not only fixes #5 but" is an emphasis, not a denial.
	notOnly = regexp.MustCompile(`(?i)\bnot\s+(?:only|just|merely|simply)\b`)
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

// readMentions returns, in order, what one text says about each reference.
func readMentions(where, text, repo string) []mention {
	var out []mention
	stripped := Strip(text)
	stripped = ghForm.ReplaceAllString(stripped, "${1}#$2")
	for _, line := range strings.Split(stripped, "\n") {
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
					pre := line[:km[2]]
					if i := strings.LastIndexAny(pre, ".;!?"); i >= 0 {
						pre = pre[i+1:]
					}
					pre = strings.NewReplacer("*", "", "_", "", "~", "").Replace(pre)
					if loc := negation.FindStringIndex(pre); loc != nil && !notOnly.MatchString(pre[loc[0]:]) {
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
			if !found {
				continue
			}
			if stays {
				mn.kind = mStays
				mn.ref.Kind = Refs
			}
			out = append(out, mn)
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
		var clash, stays *mention
		for i := range ms {
			if ms[i].kind != mClose {
				continue
			}
			for j := range ms {
				if ms[j].kind != mStays || (!strings.HasPrefix(ms[i].where, "commit ") && strings.HasPrefix(ms[j].where, "commit ")) {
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
