package main

// What the text of a workflow may contain when the pull request's run is to
// answer for main's (sametree.go). It is a list of what is known to be the same
// in both runs, not of what is known to differ: a context property or an
// action's form nobody thought of is refused. A false refusal only costs the
// wait there was before.
//
// The properties of the `github` context, and the variables of the same names:
// https://docs.github.com/en/actions/reference/workflows-and-actions/contexts
//
// The text is not parsed as YAML. Spellings that would hide a word from a
// search of the text (escapes, explicit keys, aliases used as keys) are refused
// instead.

import (
	"bytes"
	"regexp"
	"strings"
)

// workflowText finds what may differ between a pull request and main.
type workflowText struct{}

var eventDependent workflowText

// sameInBoth holds the properties of the github context that do not depend on
// the event, the ref, the commit or the person. "com" is the host name, and
// "actions" exists only as the variable GITHUB_ACTIONS.
var sameInBoth = map[string]bool{
	"com": true, "actions": true,
	"workspace": true, "action_path": true, "env": true, "output": true, "path": true,
	"step_summary": true, "state": true, "job": true, "workflow": true,
	"repository": true, "repository_id": true, "repository_owner": true,
	"repository_owner_id": true, "repositoryurl": true,
	"server_url": true, "api_url": true, "graphql_url": true, "retention_days": true,
	"run_id": true,
}

var (
	lineBreak   = regexp.MustCompile("\r\n|\r|\u0085|\u2028|\u2029")
	commentLine = regexp.MustCompile(`(?m)^[ \t]*#[^$\n]*$`)
	continued   = regexp.MustCompile(`\\\n[ \t]*`)

	githubWord = regexp.MustCompile(`(?i)github(?:_(\w*)|\s*\.\s*(\w*)|(/))?`)
	usesKey    = regexp.MustCompile(`(?i)["']?\buses["']?[ \t]*:[ \t]*(\S*)`)
	// pinnedAction is an action of a repository, at a ref. The merge does not
	// change what it runs, unless the repository is the released one (FindOwn).
	pinnedAction = regexp.MustCompile(`^["']?[A-Za-z0-9][\w-]*/[\w.-]+(?:/[\w.-]+)*@[\w./-]+["']?,?\}?$`)

	refusedText = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(secrets|\bvars\b)`),
		regexp.MustCompile(`(\\[xuU])`),
		regexp.MustCompile(`(?m)(?:^[ \t-]*|[\[{,][ \t]*)(\?)(?:\s|$)`), // an explicit key
		regexp.MustCompile(`(\*[\w-]+[ \t]+:)`),                         // an alias as a key
		// What a checkout takes instead of the commit under test.
		regexp.MustCompile(`(?i)(?:^|[^\w.-])((?:ref|repository)["']?[ \t]*:)`),
	}
)

// Find returns the first fragment of text that may not mean the same thing on a
// pull request and on main, or nil.
func (workflowText) Find(text []byte) []byte {
	text = lineBreak.ReplaceAll(text, []byte("\n"))
	text = commentLine.ReplaceAll(text, nil)
	if m := findIn(text); m != nil {
		return m
	}
	// A quoted text goes on after a backslash at the end of a line. Elsewhere
	// that backslash means nothing, so both readings are searched.
	return findIn(continued.ReplaceAll(text, nil))
}

// FindOwn returns the first mention in text of something of repo at a ref, as in
// `uses: o/r/action@main` or `go install github.com/o/r@main`, or nil. The merge
// itself moves such a ref: the pull request's run took the code from before it.
func (workflowText) FindOwn(text []byte, repo string) []byte {
	own := regexp.MustCompile(`(?i)(?:^|[^\w.-])(` + regexp.QuoteMeta(repo) + `(?:/[\w./-]*)?@[\w./-]*)`)
	text = lineBreak.ReplaceAll(text, []byte("\n"))
	text = commentLine.ReplaceAll(text, nil)
	for _, reading := range [][]byte{text, continued.ReplaceAll(text, nil)} { // as in Find
		if m := own.FindSubmatch(reading); m != nil {
			return m[1]
		}
	}
	return nil
}

func findIn(text []byte) []byte {
	for _, m := range githubWord.FindAllSubmatch(text, -1) {
		if len(m[3]) > 0 { // github/x or .github/x: a path
			continue
		}
		if !sameInBoth[strings.ToLower(string(m[1])+string(m[2]))] {
			return m[0]
		}
	}
	for _, m := range usesKey.FindAllSubmatch(text, -1) {
		if !pinnedAction.Match(m[1]) {
			return bytes.TrimSpace(m[0])
		}
		if bytes.Contains(m[1], []byte("/.github/workflows/")) {
			return bytes.TrimSpace(m[0])
		}
	}
	for _, re := range refusedText {
		if m := re.FindSubmatch(text); m != nil {
			return m[1]
		}
	}
	return nil
}
