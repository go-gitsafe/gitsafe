package reviewgate

import (
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a line looks like once its disguises are removed. The partition is:
// quoted (ignored, as the Verdict parser never reads a `>` line), a mention (a
// code span followed by prose), and the rest, where the letters the line STARTS
// with are compared with agentKey. Whatever follows the key is irrelevant: any
// separator or none, `s`, ` id`.
var (
	// htmlTag is a real tag only: `<Reviewer-agent: x>` is not one.
	htmlTag    = regexp.MustCompile(`</?[A-Za-z][A-Za-z0-9]*(?:[ \t][^<>]*)?/?>`)
	linkTarget = regexp.MustCompile(`\]\([^()]*\)|\]\[[^\[\]]*\]`)
	taskBox    = regexp.MustCompile(`^\[[ xX]\]`)
	// codeSpanStart is a code span opening the line, then what follows it.
	codeSpanStart = regexp.MustCompile("^[*_ ]*`+[^`]+`+[*_ ]*(.*)$")
	proseStart    = regexp.MustCompile(`^\pL`)
	valueShape    = regexp.MustCompile(`^\S+ \([^()]*\)[*_]*$`)
	listItem      = regexp.MustCompile(`^(?:[-+*]|[0-9]{1,9}[.)])(?:[ \t]|$)`)
)

// mention says text quotes something in a code span and then talks about it, as
// in "`Reviewer-agent:` lines are strict". A line wholly in backticks, or a span
// followed by a separator or by `<id> (<model>)`, is not a mention.
func mention(text string) bool {
	m := codeSpanStart.FindStringSubmatch(text)
	return m != nil && proseStart.MatchString(m[1]) && !valueShape.MatchString(m[1])
}

// cutKey returns text up to the letter that would end the key, or all of it
// when it has fewer letters.
func cutKey(text string) string {
	n := 0
	for i, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if n++; n == len(agentKey) {
				return text[:i+utf8.RuneLen(r)]
			}
		}
	}
	return text
}

// bare removes from text what a reader does not see as letters of the line:
// entities, HTML tags, link targets and a task box. Mathematical alphanumeric
// letters become plain ones. Punctuation and invisible characters are left to
// foldTokens.
func bare(text string) string {
	text = htmlTag.ReplaceAllString(html.UnescapeString(text), "")
	text = taskBox.ReplaceAllString(linkTarget.ReplaceAllString(text, ""), "")
	return strings.Map(func(r rune) rune {
		if r >= 0x1D400 && r <= 0x1D6A3 { // alphabets of 26 capitals then 26 small
			return 'a' + (r-0x1D400)%26
		}
		return r
	}, text)
}

// itemLines rewrites the lines of a list item that are indented by four spaces
// or more, which visibleLines would take for a code block: the item's text goes
// on there, so each becomes an item line of its own, which is never strict. A
// fence keeps its own form so that it still hides what it holds.
func itemLines(body string) string {
	lines := strings.Split(body, "\n")
	inItem := false
	for i, line := range lines {
		text := strings.TrimLeft(line, " \t")
		indented := utf8.RuneCountInString(line)-utf8.RuneCountInString(text) >= 4 || strings.HasPrefix(line, "\t")
		switch {
		case text == "":
		case indented && inItem:
			if fenceOpen.MatchString(text) {
				lines[i] = text
			} else {
				lines[i] = "- " + text
			}
		case text == line:
			inItem = listItem.MatchString(text)
		case listItem.MatchString(text):
			inItem = true
		}
	}
	return strings.Join(lines, "\n")
}
