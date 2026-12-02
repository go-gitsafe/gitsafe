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
// Two separate decisions, in this order:
//
//  1. REFUSE: every linked comment of this pull request (the first MaxLinked) is
//     read and a blocking or non-approving verdict (DEFECT, BLOCK, CHANGES...) in
//     ANY of them refuses, whatever the order or the number of links, and whether
//     or not that comment would otherwise count (a stale SHA, another account).
//  2. UPGRADE the wording, only when all of: at least MinAgents and at most
//     MaxLinked links, none to another pull request or repository; each comment
//     readable, written by the summary's own account, answered with an issue_url
//     (inline: pull_request_url) naming this pull request, in state APPROVED or
//     COMMENTED, bound to the full head SHA, with an approving Verdict line and
//     exactly one `Reviewer-agent: <id> (<model>)` line whose id and model use the
//     closed alphabet of agentToken, with distinct ids. Any other doubt keeps the
//     plain "NOT independent" classification.
//
// Third-party text reaches a public stamp, so only what the alphabet admits is
// ever printed, and the models in code spans.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	// MaxLinked bounds the per-agent comments read; with more links the first
	// MaxLinked are still scanned for a blocking verdict, but nothing is upgraded.
	MaxLinked = 10
	// MinAgents is how many distinct agents make a review "by N agents".
	MinAgents = 2
)

var (
	agentLine = regexp.MustCompile(`^Reviewer-agent:[ \t]+([^\s()]+)[ \t]+\(([^()]+)\)$`)
	// agentToken is the closed alphabet of a Reviewer-agent id and model.
	agentToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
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
// line of body. ok is false when there is no such line, when there is more than
// one (which agent wrote the comment would be ambiguous), or when the id or the
// model leaves the closed alphabet [A-Za-z0-9][A-Za-z0-9._:-]{0,63}: that text
// ends up in a public stamp.
func ReviewerAgent(body string) (id, model string, ok bool) {
	n := 0
	for _, line := range visibleLines(body) {
		if m := agentLine.FindStringSubmatch(line); m != nil {
			id, model = m[1], strings.TrimSpace(m[2])
			n++
		}
	}
	if n != 1 || !agentToken.MatchString(id) || !agentToken.MatchString(model) {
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

// canonical is the URL rebuilt from (kind, id): what the stamp prints, never the
// raw text of the summary.
func canonical(repo string, number int, r ref) string {
	frag := map[string]string{"review": "pullrequestreview-", "comment": "issuecomment-", "inline": "discussion_r"}[r.kind]
	return fmt.Sprintf("https://github.com/%s/pull/%d#%s%d", repo, number, frag, r.id)
}

// upgrade tries to show that the unverified review `res`, whose summary is
// body, rests on per-agent verdict comments. It returns (res, nil) unchanged
// when it cannot, and an error only to REFUSE (a linked comment blocks).
func upgrade(get func(string, any) error, api, repo string, number int, headSHA, summaryURL, body string, res Result) (Result, error) {
	links, allHere := LinkedComments(body, repo, number)
	self, _ := parse(summaryURL, repo, number)
	var per []ref
	seen := map[ref]bool{self: true}
	for _, l := range links {
		if r, err := parse(l, repo, number); err == nil && !seen[r] {
			seen[r] = true
			per = append(per, r)
		}
	}
	eligible := allHere && len(per) >= MinAgents && len(per) <= MaxLinked
	scan := per
	if len(scan) > MaxLinked {
		scan = scan[:MaxLinked]
	}
	ids := map[string]bool{}
	models := map[string]bool{}
	var urls []string
	for _, r := range scan {
		path := map[string]string{
			"review":  fmt.Sprintf("pulls/%d/reviews/%d", number, r.id),
			"comment": fmt.Sprintf("issues/comments/%d", r.id),
			"inline":  fmt.Sprintf("pulls/comments/%d", r.id),
		}[r.kind]
		var it item
		if err := get(fmt.Sprintf("%s/repos/%s/%s", api, repo, path), &it); err != nil {
			eligible = false // UNREAD: never an upgrade; the others are still scanned
			continue
		}
		// A blocking or non-approving verdict refuses, as it would in the summary,
		// whoever wrote the comment and whatever SHA it names (a round-1 DEFECT
		// that stays linked blocks: link only the verdicts of the head).
		_, verr := verdict(it.Body)
		if verr != nil && !errors.Is(verr, errNoVerdict) {
			return Result{}, fmt.Errorf("linked review %s: %w", canonical(repo, number, r), verr)
		}
		if verr != nil {
			eligible = false
			continue
		}
		// The API's own word for where it sits: required, not just checked when given.
		switch r.kind {
		case "comment":
			eligible = eligible && strings.HasSuffix(it.IssueURL, fmt.Sprintf("/issues/%d", number))
		case "inline":
			eligible = eligible && strings.HasSuffix(it.PullURL, fmt.Sprintf("/pulls/%d", number))
		}
		switch {
		case it.State == "APPROVED", it.State == "COMMENTED":
		case it.State == "" && r.kind != "review":
		default:
			eligible = false
		}
		if sha(it.Body, headSHA) != nil || !strings.EqualFold(it.User.Login, res.Reviewer) || it.User.Login == "" {
			eligible = false
		}
		id, model, ok := ReviewerAgent(it.Body)
		key := strings.ToLower(id)
		if !ok || ids[key] {
			eligible = false
			continue
		}
		ids[key] = true
		models[model] = true
		urls = append(urls, canonical(repo, number, r))
	}
	if !eligible {
		return res, nil
	}
	// Every comment above added a DISTINCT id, or eligible was cleared.
	ms := make([]string, 0, len(models))
	for m := range models {
		ms = append(ms, codeSpan(m))
	}
	sort.Strings(ms)
	res.Agents, res.Model, res.Verdicts = len(ids), strings.Join(ms, ", "), urls
	return res, nil
}

// agentsClause is the shared sentence of the line and the stamp.
func (r Result) agentsClause() string {
	short := r.HeadSHA
	if len(short) > 7 {
		short = short[:7]
	}
	return fmt.Sprintf("reviewed by %d independent adversarial AI agents (%s): verdicts %s, each bound to %s; all comments posted from the same GitHub account (%s), so agent independence is attested by the per-agent comments, not proven by identity",
		r.Agents, r.Model, strings.Join(r.Verdicts, " "), short, shown(r.Reviewer))
}
