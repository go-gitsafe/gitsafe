package reviewgate

// Per-agent verdict comments (gitsafe review independence).
//
// Every reviewer agent of the fleet posts under the author's GitHub account, so
// the gate cannot tell them from the author by login. When the --review summary
// LINKS the verdict comment each agent posted itself, the claim "N independent
// agents reviewed this" is backed by N public comments, each bound to the head
// SHA, each with its own `Reviewer-agent: <id> (<model>)` line. That is still an
// attestation (anybody can type those lines), but a verifiable one, and the stamp
// says so instead of saying the author reviewed their own code.
//
// The upgrade is all or nothing, and every doubt keeps the plain
// "NOT independent" classification: fewer than MinAgents linked comments, more
// than MaxLinked, a link to another pull request or another kind of page, an
// unreadable comment, a comment bound to another SHA, without a Verdict line or
// without exactly one Reviewer-agent line, or a repeated id. A linked comment
// whose verdict is DEFECT, BLOCK or any other non-approving word is a REFUSAL,
// as it would be were it the summary.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	// MaxLinked bounds the per-agent comments read; more links are not read at
	// all and the review stays "NOT independent".
	MaxLinked = 10
	// MinAgents is how many distinct agents make a review "by N agents".
	MinAgents = 2
)

var (
	agentLine = regexp.MustCompile(`^Reviewer-agent:[ \t]+([^\s()]+)[ \t]+\(([^()]+)\)$`)
	// linkRE finds the candidate links of a summary: a github.com URL with a
	// comment or review fragment.
	linkRE = regexp.MustCompile(`https://github\.com/[^\s<>()\[\]"'` + "`" + `]*#(?:issuecomment-|pullrequestreview-|discussion_r)[0-9]+`)
)

// visibleLines are the lines of body a reader sees as the reviewer's own: not in
// an HTML comment, a fenced code block or an indented code block.
func visibleLines(body string) []string {
	body = htmlComment.ReplaceAllString(body, "")
	if i := strings.Index(body, "<!--"); i >= 0 {
		body = body[:i]
	}
	var out []string
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t\r")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		text := strings.TrimLeft(line, " ")
		if fence != "" {
			if indent <= 3 && strings.HasPrefix(text, fence) && strings.Trim(text, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if indent >= 4 || strings.HasPrefix(text, "\t") {
			continue
		}
		if m := fenceOpen.FindString(text); m != "" && !(m[0] == '`' && strings.Contains(text[len(m):], "`")) {
			fence = m
			continue
		}
		out = append(out, text)
	}
	return out
}

// ReviewerAgent returns the id and model of the `Reviewer-agent: <id> (<model>)`
// line of body. ok is false when there is no such line or more than one (which
// agent wrote the comment would be ambiguous).
func ReviewerAgent(body string) (id, model string, ok bool) {
	n := 0
	for _, line := range visibleLines(body) {
		if m := agentLine.FindStringSubmatch(line); m != nil {
			id, model = m[1], strings.TrimSpace(m[2])
			n++
		}
	}
	if n != 1 || id == "" || model == "" {
		return "", "", false
	}
	return id, model, true
}

// LinkedComments returns the distinct links of body to comments or reviews, in
// order of appearance, and says whether every one of them is on pull request
// number of repo (a link to another pull request or repository makes the whole
// summary unfit for the upgrade). Links inside code blocks and HTML comments are
// ignored.
func LinkedComments(body, repo string, number int) (links []string, allHere bool) {
	allHere = true
	seen := map[string]bool{}
	for _, line := range visibleLines(body) {
		for _, raw := range linkRE.FindAllString(line, -1) {
			if seen[raw] {
				continue
			}
			seen[raw] = true
			links = append(links, raw)
			if _, err := parse(raw, repo, number); err != nil {
				allHere = false
			}
		}
	}
	return links, allHere
}

// upgrade tries to show that the unverified review `res`, whose summary is
// body, rests on per-agent verdict comments. It returns (res, nil) unchanged
// when it cannot, and an error only to REFUSE (a linked comment blocks).
func upgrade(get func(string, any) error, api, repo string, number int, headSHA, summaryURL, body string, res Result) (Result, error) {
	links, allHere := LinkedComments(body, repo, number)
	self, _ := parse(summaryURL, repo, number)
	var per []string
	for _, l := range links {
		if r, err := parse(l, repo, number); err == nil && r == self {
			continue // the summary itself
		}
		per = append(per, l)
	}
	if !allHere || len(per) < MinAgents || len(per) > MaxLinked {
		return res, nil
	}
	ids := map[string]bool{}
	models := map[string]bool{}
	logins := map[string]bool{strings.ToLower(res.Reviewer): true}
	loginShown := []string{res.Reviewer}
	for _, l := range per {
		r, _ := parse(l, repo, number)
		path := map[string]string{
			"review":  fmt.Sprintf("pulls/%d/reviews/%d", number, r.id),
			"comment": fmt.Sprintf("issues/comments/%d", r.id),
			"inline":  fmt.Sprintf("pulls/comments/%d", r.id),
		}[r.kind]
		var it item
		if err := get(fmt.Sprintf("%s/repos/%s/%s", api, repo, path), &it); err != nil {
			return res, nil // UNREAD: never an upgrade
		}
		if (it.IssueURL != "" && !strings.HasSuffix(it.IssueURL, fmt.Sprintf("/issues/%d", number))) ||
			(it.PullURL != "" && !strings.HasSuffix(it.PullURL, fmt.Sprintf("/pulls/%d", number))) {
			return res, nil
		}
		// A blocking or non-approving verdict refuses, as it would in the summary.
		if _, err := verdict(it.Body); err != nil && !errors.Is(err, errNoVerdict) {
			return Result{}, fmt.Errorf("linked review %s: %w", l, err)
		} else if err != nil {
			return res, nil
		}
		switch {
		case it.State == "APPROVED", it.State == "COMMENTED":
		case it.State == "" && r.kind != "review":
		default:
			return res, nil
		}
		if sha(it.Body, headSHA) != nil {
			return res, nil
		}
		id, model, ok := ReviewerAgent(it.Body)
		key := strings.ToLower(id)
		if !ok || ids[key] {
			return res, nil
		}
		ids[key] = true
		models[model] = true
		if lg := strings.ToLower(it.User.Login); !logins[lg] {
			logins[lg] = true
			loginShown = append(loginShown, shown(it.User.Login))
		}
	}
	// Every comment above added a DISTINCT id or returned, and len(per) >= MinAgents.
	ms := make([]string, 0, len(models))
	for m := range models {
		ms = append(ms, m)
	}
	sort.Strings(ms)
	res.Agents, res.Model, res.Verdicts, res.Logins = len(ids), strings.Join(ms, ", "), per, loginShown
	return res, nil
}

// agentsClause is the shared sentence of the line and the stamp.
func (r Result) agentsClause() string {
	short := r.HeadSHA
	if len(short) > 7 {
		short = short[:7]
	}
	acct := "all comments posted from the same GitHub account (" + shown(r.Logins[0]) + ")"
	if len(r.Logins) > 1 {
		acct = "comments posted from the GitHub accounts " + strings.Join(r.Logins, ", ")
	}
	return fmt.Sprintf("reviewed by %d independent adversarial AI agents (%s): verdicts %s, each bound to %s; %s, so agent independence is attested by the per-agent comments, not proven by identity",
		r.Agents, r.Model, strings.Join(r.Verdicts, " "), short, acct)
}
