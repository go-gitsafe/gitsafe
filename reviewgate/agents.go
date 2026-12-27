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
//     So does a linked comment whose Reviewer-agent lines, loosely recognised,
//     are not exactly one well-formed line (see badAgentLines).
//  2. UPGRADE the wording, only when all of: at least MinAgents and at most
//     MaxLinked links, none to another pull request or repository; each comment
//     readable, written by the summary's own account, answered with an issue_url
//     (inline: pull_request_url) naming this pull request, in state APPROVED or
//     COMMENTED, bound to the full head SHA, with an approving Verdict line and
//     exactly one `Reviewer-agent: <id> (<model>)` line whose id and model use the
//     closed alphabet of agentToken, with distinct ids. Any other doubt keeps the
//     plain "NOT independent" classification.
//
// Exception to 1 (supersession): a linked DEFECT is skipped, and named in the
// output, only when it is bound to a full 40-hex SHA other than the head (and
// names no abbreviation of the head), and BOTH it and the citing review carry
// an explicit `Reviewer-agent:` line, equal, from the same account. A `Reviewed-by`
// line names a model, not an agent, and is never an identity. See supersedable.
//
// Second exception (go-gitsafe/gitsafe, apfs#87): a linked comment with a Verdict
// line that cannot be parsed ("**Verdict: APPROVE.** This commit answers...") is
// skipped, and named, only when EVERY one of its unparseable Verdict lines BEGINS
// with an approving word (APPROVE, MERGE, MERGE-OK, SOUND, upper-case) followed by
// a non-word character, its parseable lines are approving and agree, no refusal
// word (block, defect(s), changes, reject(ed), "do not merge", folded for case,
// confusable letters and zero-width characters) appears ANYWHERE in the body, it
// names the head or a 40-hex SHA that is a commit of this pull request, and the
// same two conditions as above hold (same account, equal explicit Reviewer-agent).
// Any other unparseable value refuses. See supersedableUnparseable.
//
// Third-party text reaches a public stamp, so only what the alphabet admits is
// ever printed, and the models in code spans.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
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

// agentKey is what the key of a Reviewer-agent line folds to (see isAgentLine).
const agentKey = "revieweragent"

// isAgentLine says line is MEANT as a Reviewer-agent line: not quoted, not a
// mention in a code span, and its letters start with agentKey, whatever the
// Markdown or HTML around them, the case, what follows, or the zero-width and
// look-alike letters inside (up to three non-ASCII letters may stand for any
// letter). A backtick left inside the key is a mention, so the line is prose.
// This only ever refuses: counting stays with agentLine.
func isAgentLine(line string) bool {
	text := block.ReplaceAllString(strings.TrimLeft(line, " \t"), "")
	found := !strings.HasPrefix(text, ">") // quoted, as for the Verdict line
	if !mention(text) {
		text = strings.ReplaceAll(text, "`", "") // only decoration here
	}
	key := cutKey(bare(text))
	if !found || strings.Contains(key, "`") {
		return false
	}
	got := []rune(strings.Join(foldTokens(key), ""))
	if len(got) != len(agentKey) {
		return false
	}
	other := 0
	for i, r := range got {
		if r == rune(agentKey[i]) {
			continue
		}
		if r <= unicode.MaxASCII {
			return false
		}
		other++
	}
	return other <= 3
}

// malformedAgentLine returns the first visible line of body that starts with
// `Reviewer-agent:` when none of the lines that do is well formed: the comment
// was meant as a per-agent verdict and would otherwise be dropped without a word.
// A comment with several lines is left to badAgentLines, which names them all.
// Every line it returns is one badAgentLines refuses too: it only shapes the
// message of the commonest mistake.
func malformedAgentLine(body string) (string, bool) {
	if len(badAgentLines(body)) > 1 {
		return "", false
	}
	bad := ""
	for _, line := range visibleLines(body) {
		if !strings.HasPrefix(line, "Reviewer-agent:") {
			continue
		}
		if m := agentLine.FindStringSubmatch(line); m != nil && agentToken.MatchString(m[1]) && agentToken.MatchString(strings.TrimSpace(m[2])) {
			return "", false
		}
		if bad == "" {
			bad = line
		}
	}
	return bad, bad != ""
}

// badAgentLines returns the lines of body meant as Reviewer-agent lines when
// they are not exactly one well-formed line, and nothing otherwise: such a
// comment was meant as a per-agent verdict and would be dropped without a word.
func badAgentLines(body string) []string {
	var lines []string
	// The list item reading only ADDS lines: it can never hide one.
	shown := visibleLines(body)
	all := slices.Clone(shown)
	for _, line := range visibleLines(itemLines(body)) {
		if !slices.Contains(shown, line) {
			all = append(all, line)
		}
	}
	for _, line := range all {
		if isAgentLine(line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 1 {
		if m := agentLine.FindStringSubmatch(lines[0]); m != nil && agentToken.MatchString(m[1]) && agentToken.MatchString(strings.TrimSpace(m[2])) {
			return nil
		}
	}
	return lines
}

// lineCause says what is wrong with the lines badAgentLines returned.
func lineCause(bad []string) string {
	if len(bad) == 1 {
		return "it is not written exactly as"
	}
	return "want exactly one, written exactly as"
}

// maxNamedLines bounds the lines a refusal quotes.
const maxNamedLines = 5

// quoteLines names each line, clipped and quoted: third-party text goes to a
// terminal.
func quoteLines(lines []string) string {
	var q []string
	for _, line := range lines[:min(len(lines), maxNamedLines)] {
		q = append(q, fmt.Sprintf("%q", clip(line)))
	}
	if n := len(lines) - len(q); n > 0 {
		q = append(q, fmt.Sprintf("and %d more", n))
	}
	return strings.Join(q, ", ")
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
func upgrade(get func(string, any) error, api, repo string, number int, headSHA, summaryURL, body string, commits map[string]bool, res Result) (Result, error) {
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
	var urls, supersededURLs []string
	sumID := agentIdentity(body)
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
		_, verr := verdict(it.Body, headSHA)
		why, superseded := "", false
		if verr != nil && !errors.Is(verr, errNoVerdict) {
			here := r.kind == "review" ||
				(r.kind == "comment" && strings.HasSuffix(it.IssueURL, fmt.Sprintf("/issues/%d", number))) ||
				(r.kind == "inline" && strings.HasSuffix(it.PullURL, fmt.Sprintf("/pulls/%d", number)))
			switch {
			case onlyStale(it.Body):
				why, superseded = supersedable(it, res.Reviewer, headSHA, sumID, commits)
				superseded = superseded && here
			case unparseableApproval(it.Body):
				why, superseded = supersedableUnparseable(it, res.Reviewer, headSHA, sumID, commits)
				superseded = superseded && here
			}
		}
		if line, bad := malformedAgentLine(it.Body); bad {
			// %q: third-party text goes to a terminal.
			return Result{}, fmt.Errorf("linked review %s: its line %q is not `Reviewer-agent: <id> (<model>)` with id and model in [A-Za-z0-9._:-], starting with a letter or digit, at most 64 characters", canonical(repo, number, r), clip(line))
		}
		// Stricter: a loosely written key, or several lines.
		if bad := badAgentLines(it.Body); len(bad) == 1 {
			return Result{}, fmt.Errorf("linked review %s: its Reviewer-agent line %s is not written exactly as `Reviewer-agent: <id> (<model>)` with id and model in [A-Za-z0-9._:-], starting with a letter or digit, at most 64 characters", canonical(repo, number, r), quoteLines(bad))
		}
		if bad := badAgentLines(it.Body); len(bad) > 0 {
			return Result{}, fmt.Errorf("linked review %s: its Reviewer-agent line(s) %s: want exactly one, as `Reviewer-agent: <id> (<model>)` with id and model in [A-Za-z0-9._:-], starting with a letter or digit, at most 64 characters", canonical(repo, number, r), quoteLines(bad))
		}
		if superseded {
			// The citing summary's identity is what supersedes: its lines too.
			if bad := badAgentLines(body); len(bad) > 0 {
				return Result{}, fmt.Errorf("the cited review %s cannot supersede %s: its Reviewer-agent line(s) %s: %s `Reviewer-agent: <id> (<model>)`", summaryURL, canonical(repo, number, r), quoteLines(bad), lineCause(bad))
			}
			// Named in the output, never counted as an agent verdict.
			supersededURLs = append(supersededURLs, canonical(repo, number, r))
			eligible = false
			continue
		}
		if why != "" {
			verr = fmt.Errorf("%w%s", verr, why) // what is missing, for the operator
		}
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
	res.Superseded = supersededURLs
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

// agentIdentity is the lower-cased "id (model)" of the one Reviewer-agent line of
// body, or "" when there is none (or more than one, or a hostile one). The
// `Reviewed-by: N agent(s), <model>` line names a model, never an agent, and is
// not an identity.
func agentIdentity(body string) string {
	id, model, ok := ReviewerAgent(body)
	if !ok {
		return ""
	}
	return strings.ToLower(id + " (" + model + ")")
}

// supersedable says whether a linked comment whose verdict refused (verr) is a
// DEFECT or CHANGES superseded by the cited review, which is bound to head and
// is written by reviewer. ALL must hold: the verdict word is DEFECT or CHANGES
// (a BLOCK is never superseded); the comment is written by the same account as the cited review;
// it names at least one full 40-hex SHA and none of its hex runs is the head or
// an abbreviation of it; both comments carry an explicit `Reviewer-agent:` line
// and the two are equal. why is a refusal's suffix naming what is missing.
func supersedable(it item, reviewer, head, citingID string, commits map[string]bool) (why string, ok bool) {
	full := false
	for _, run := range hexRuns.FindAllString(strings.ToLower(it.Body), -1) {
		switch {
		case run == head, len(run) >= 7 && strings.HasPrefix(head, run):
			return "", false // bound to (or naming) the current head: it applies
		case len(run) == 40 && commits[run]:
			full = true // a commit of this pull request, not any 40-hex run
		}
	}
	if !full {
		return "", false // no full SHA: nothing shows it is about an older head
	}
	own := agentIdentity(it.Body)
	if own == "" || citingID == "" {
		return " (bound to an older head, but the Reviewer-agent identity is missing on the DEFECT/CHANGES or on the citing review, so it cannot be shown superseded; a `Reviewed-by` line names a model, not an agent)", false
	}
	if own != citingID {
		return " (bound to an older head, but its Reviewer-agent differs from the citing review's: another agent's DEFECT or CHANGES is not superseded)", false
	}
	if it.User.Login == "" || !strings.EqualFold(it.User.Login, reviewer) {
		return " (bound to an older head, but written by another account than the citing review)", false
	}
	return "", true
}

// approvingStart is the ONLY shape of an unparseable Verdict value that may be
// skipped: an upper-case approving word, then `.` or `!` (emphasis is already
// stripped) or the end of the line, and anything after that. So `APPROVE. The
// diff is limited...` restates an approval, but `MERGE after the fix`,
// `APPROVE if CI passes`, `APPROVE, but...`, `APPROVED` and `MERGE-NOT` do not.
var approvingStart = regexp.MustCompile(`^(APPROVE|MERGE-OK|MERGE|SOUND)([.!]|$)`)

// confusable maps letters that look like a Latin one (Cyrillic, Greek) to it, for
// the refusal-word scan only.
var confusable = map[rune]rune{
	'а': 'a', 'в': 'b', 'с': 'c', 'е': 'e', 'н': 'h', 'і': 'i', 'к': 'k', 'м': 'm', 'о': 'o', 'р': 'p', 'ѕ': 's', 'т': 't', 'х': 'x', 'ү': 'y',
	'ı': 'i', // dotless i: Turkish lower case of I, so "WAITING" folds either way
	'α': 'a', 'β': 'b', 'ε': 'e', 'η': 'n', 'ι': 'i', 'κ': 'k', 'μ': 'u', 'ν': 'v', 'ο': 'o', 'ρ': 'p', 'τ': 't', 'υ': 'u', 'χ': 'x',
}

// foldTokens lower-cases body, drops zero-width and other format characters and
// combining marks, maps confusable and full-width letters to Latin, and splits on
// everything that is not a letter or a digit.
func foldTokens(body string) []string {
	var b strings.Builder
	for _, r := range body {
		switch {
		case unicode.Is(unicode.Cf, r), unicode.Is(unicode.Mn, r):
			continue
		case r >= 0xFF21 && r <= 0xFF3A, r >= 0xFF41 && r <= 0xFF5A:
			r = r&0x1F | 0x60 // full-width letter -> ASCII lower
		}
		r = unicode.ToLower(r)
		if m, ok := confusable[r]; ok {
			r = m
		}
		b.WriteRune(r)
	}
	return strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// refusalWord says body holds, as a whole word after foldTokens, one of block,
// defect(s), changes, reject(ed), or the words "do not merge" in a row. Whole words
// only: "not blocking", "blocks already" and "no code change" are prose.
func refusalWord(body string) bool {
	var two, one string // the two tokens before t: no index arithmetic to be off by one
	for _, t := range foldTokens(body) {
		switch t {
		case "block", "defect", "defects", "changes", "reject", "rejected":
			return true
		case "merge":
			if (two == "do" || two == "don") && (one == "not" || one == "t") {
				return true
			}
		}
		two, one = one, t
	}
	return false
}

// hedgeStrong are the words that negate or condition an approval wherever they
// stand after the approving word. A negator (not, no, never, "n't" = "t") is a
// hedge only when it shares a SENTENCE with an action word (hedgedSentence):
// "documented as not covered" is description, "not ready to merge" is not.
// Whole words, after foldTokens; "don't" folds to "don", "t". This prose scan is
// best-effort defence in depth: the authority is the clean superseding review.
var hedgeStrong = map[string]bool{
	"never": true, "don": true, "without": true, "unless": true, "until": true,
	"but": true, "however": true, "if": true, "after": true, "before": true,
	"once": true, "pending": true,
	// words that hedge on their own, whatever follows
	"hold": true, "conditional": true, "except": true, "excepting": true,
	"retract": true, "retracts": true, "retracted": true, "retracting": true,
}

// hedgeLemma maps the inflected forms of the verbs that hedge only inside a
// construction to their lemma. Ordinary review words ("the invariant holds", "no
// rebase needed", "the test waits for it") hedge nowhere by themselves, so the
// verb is inflected but the CONSTRUCTION decides (hedgePhrase).
var hedgeLemma = map[string]string{
	"need": "need", "needs": "need", "needed": "need", "needing": "need",
	"require": "require", "requires": "require", "required": "require", "requiring": "require",
	"wait": "wait", "waits": "wait", "waited": "wait", "waiting": "wait",
	"hold": "hold", "holds": "hold", "holding": "hold", "held": "hold",
	"await": "await", "awaits": "await", "awaited": "await", "awaiting": "await",
	"premature": "premature", "prematurely": "premature",
	"conditionally": "conditionally",
	"subject":       "subject",
	"on":            "on", "pre": "pre",
}

var (
	// hedgeQuant are the quantifiers that make "need/require X pass" a request for
	// ANOTHER pass; "requires one pass over the input" describes code.
	hedgeQuant = map[string]bool{"another": true, "more": true, "further": true, "additional": true, "extra": true, "second": true}
	hedgeRound = map[string]bool{
		"pass": true, "passes": true, "look": true, "looks": true, "review": true, "reviews": true,
		"round": true, "rounds": true, "iteration": true, "iterations": true,
		"work": true, "changes": true, "fixes": true,
	}
	// hedgeDet are determiners skipped between a hedge verb and its object.
	hedgeDet = map[string]bool{"the": true, "a": true, "an": true, "our": true, "their": true, "my": true, "your": true, "its": true, "this": true, "that": true}
	// hedgeReviewNoun are the objects that point at the REVIEW or the MERGE, not at
	// program behaviour: "waiting on L2", "subject to approval", "awaits the author".
	hedgeReviewNoun = map[string]bool{
		"review": true, "reviews": true, "reviewer": true, "reviewers": true, "l2": true, "ci": true,
		"author": true, "maintainer": true, "maintainers": true, "owner": true,
		"confirmation": true, "approval": true, "signoff": true, "decision": true, "verdict": true,
		"fix": true, "fixes": true, "feedback": true, "response": true, "answer": true,
		"checks": true, "verification": true, "pass": true, "passes": true, "look": true, "round": true,
		"merge": true, "release": true, "rebase": true,
	}
)

// hedgeObject says the object that starts at toks[j] (after one determiner) is a
// review noun; end says an empty object (end of the sentence) counts.
func hedgeObject(toks []string, j int, end bool) bool {
	rest := append(toks[min(j, len(toks)):len(toks):len(toks)], "", "") // "" marks the end
	if hedgeDet[rest[0]] {
		rest = rest[1:]
	}
	if rest[0] == "" {
		return end
	}
	return hedgeReviewNoun[rest[0]]
}

// hedgePhrase says the tokens at toks[i:] open a hedge construction: need or
// require + a quantifier + a pass/look/review/round ("Need another pass", "Needed
// one more review", "Requires a second look"); waiting/waited/wait + for/on; on
// hold; hold/holding/held + off/back/until/on; conditionally + on/upon; subject
// to; except + that/for; pre-mature. toks are foldTokens output (lower case).
func hedgePhrase(toks []string, i int) bool {
	at := func(j int) string {
		if j < len(toks) {
			return toks[j]
		}
		return ""
	}
	n1, n2, n3 := at(i+1), at(i+2), at(i+3)
	switch hedgeLemma[toks[i]] {
	case "need", "require":
		// "Needs a rebase", "Needs review", "Needs to be rebased" hedge as on main;
		// only a negator before it ("Nothing else needs changing") clears it.
		if toks[i] == "needs" && (n1 == "work" || n1 == "changes" || n1 == "fixes") {
			return true // as on main, whatever stands before it
		}
		if toks[i] == "needs" && !hedgeNegated(toks, i) {
			return true
		}
		if n1 == "a" || n1 == "one" { // "a second look", "one more review"
			n1, n2, n3 = n2, n3, at(i+4)
		}
		return hedgeQuant[n1] && (hedgeRound[n2] || (hedgeQuant[n2] && hedgeRound[n3]))
	case "wait":
		// "waits for the goroutine" and "no wait is introduced" describe code. A
		// hedge is an imperative at the sentence start, or waiting/waited/wait on
		// a review noun (or on nothing at all).
		// The bare verb "wait" hedges as on main ("Fine, wait for the benchmarks"),
		// unless a negator or determiner stands right before it ("No wait is
		// introduced", "a wait").
		if toks[i] == "wait" && (i == 0 || !(hedgeNegator[toks[i-1]] || toks[i-1] == "nothing" || hedgeDet[toks[i-1]])) {
			return true
		}
		if n1 != "for" && n1 != "on" && n1 != "until" {
			return toks[i] == "waiting" && n1 == ""
		}
		return hedgeObject(toks, i+2, true)
	case "await":
		return hedgeObject(toks, i+1, true)
	case "premature":
		// The adjective hedges on its own ("Premature, the API is unsettled");
		// the adverb "returns prematurely" describes code unless the sentence is
		// about approving or merging, or is the word alone.
		if toks[i] == "premature" {
			return true
		}
		for _, t := range toks {
			if actionWord(t) {
				return true
			}
		}
		return len(toks) == 1
	case "hold":
		return (toks[i] != "holds") && (n1 == "off" || n1 == "back" || n1 == "until")
	case "conditionally": // "on hold" needs no case: hold is a hedgeStrong word
		return n1 == "on" || n1 == "upon"
	case "subject":
		return n1 == "to" && hedgeObject(toks, i+2, false)
	case "pre":
		return n1 == "mature"
	}
	return toks[i] == "except" && (n1 == "that" || n1 == "for")
}

var hedgeNegator = map[string]bool{"not": true, "no": true, "never": true, "t": true, "cannot": true}

// hedgeNegated says a negator (or "nothing") stands right before toks[i], or one
// filler word before it ("Nothing else needs changing", "No one needs to wait").
// Commas are folded away by the tokenizer, so a negator in an earlier clause
// ("No blockers, needs a rebase") must not clear the hedge: only adjacency counts.
func hedgeNegated(toks []string, i int) bool {
	neg := func(t string) bool { return hedgeNegator[t] || t == "nothing" }
	if i >= 1 && neg(toks[i-1]) {
		return true
	}
	if i >= 2 && neg(toks[i-2]) {
		switch toks[i-1] {
		case "else", "one", "more", "further":
			return true
		}
	}
	return false
}

// actionWord says token is about merging, readiness, landing, shipping,
// approving or releasing (stems and inflections).
func actionWord(t string) bool {
	if t == "ready" || t == "readiness" {
		return true
	}
	for _, p := range []string{"merg", "land", "ship", "approv", "releas"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// hedgedSentence says one sentence holds a hedge word or construction
// (hedgeStrong, hedgePhrase), or a negator and an action word. Every hedge rule
// is scoped to ONE sentence: a construction never spans a sentence end.
func hedgedSentence(s string) bool {
	neg, act, only := false, false, true // only: nothing but negators and "yet"
	toks := foldTokens(s)
	for i, t := range toks {
		if hedgeStrong[t] || hedgePhrase(toks, i) {
			return true
		}
		neg = neg || hedgeNegator[t]
		act = act || actionWord(t)
		only = only && (hedgeNegator[t] || t == "yet")
	}
	return neg && (act || only)
}

// hedged says the text after an approving word negates or conditions it: a
// hedgeStrong word anywhere in tail, or a negator beside an action word in one
// sentence. A sentence ends at `.`, `!` or `?` followed by white space or the end
// of the text, so "v1.2 not ready" is one sentence.
func hedged(tail string) bool {
	start := 0
	for i, r := range tail {
		if r != '.' && r != '!' && r != '?' {
			continue
		}
		end := i + 1
		if end < len(tail) && tail[end] != ' ' && tail[end] != '\t' {
			continue
		}
		if hedgedSentence(tail[start:i]) {
			return true
		}
		start = end
	}
	return hedgedSentence(tail[start:])
}

// unparseableApproval says the Verdict lines of body are, besides at least one
// line that cannot be parsed, only approving lines that agree in word; that every
// unparseable line BEGINS with an approving word (approvingStart: an allow-list,
// every other value refuses) that a clean line of the same body repeats; and that no refusal word appears anywhere in the body
// (refusalWord). A body with no unparseable line, or no approving line, is not one.
func unparseableApproval(body string) bool {
	rests := verdictRests(body)
	word, unparsed := "", ""
	for _, raw := range rests {
		w, _ := splitVerdict(raw)
		switch {
		case raw == tooBig || w == "CHANGES" || blocking[w]:
			return false
		case approving[w]:
			if word != "" && w != word {
				return false // parseable verdicts disagree
			}
			word = w
		default:
			var aw string // the approving word the line begins with, "" if none
			if loc := approvingStart.FindStringSubmatchIndex(raw); loc != nil && !hedged(raw[loc[1]:]) {
				aw = raw[loc[2]:loc[3]]
			}
			if aw == "" || (unparsed != "" && unparsed != aw) {
				return false
			}
			unparsed = aw
		}
	}
	// The unparseable line only restates a clean one: same word, same comment.
	return unparsed != "" && unparsed == word && !refusalWord(body)
}

// supersedableUnparseable says whether a linked comment that holds an unparseable
// Verdict line (see unparseableApproval) is superseded by the cited review. ALL
// must hold: it is bound to the head or to an older full SHA, never to an
// abbreviation of the head alone; both comments carry an explicit
// `Reviewer-agent:` line and the two are equal; it is written by the same account
// as the cited review. why is a refusal's suffix naming what is missing.
func supersedableUnparseable(it item, reviewer, head, citingID string, commits map[string]bool) (why string, ok bool) {
	// An abbreviation binds nothing but refuses nothing either: only a full SHA of
	// the head or of a commit of the pull request binds the comment.
	bound := false
	for _, run := range hexRuns.FindAllString(strings.ToLower(it.Body), -1) {
		if run == head || (len(run) == 40 && commits[run]) {
			bound = true
		}
	}
	if !bound {
		return " (its verdict line cannot be parsed, and the comment names no full SHA that is the head or a commit of this pull request (an abbreviation does not bind it): it cannot be shown bound to the head or an older commit)", false
	}
	own := agentIdentity(it.Body)
	if own == "" || citingID == "" {
		return " (its verdict line cannot be parsed, and the Reviewer-agent identity is missing on this comment or on the citing review, so it cannot be shown superseded; a `Reviewed-by` line names a model, not an agent)", false
	}
	if own != citingID {
		return " (its verdict line cannot be parsed, and its Reviewer-agent differs from the citing review's: another agent's comment is not superseded)", false
	}
	if it.User.Login == "" || !strings.EqualFold(it.User.Login, reviewer) {
		return " (its verdict line cannot be parsed, and it is written by another account than the citing review)", false
	}
	return "", true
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
