// Package reviewgate is the one place that decides whether a pull request has
// REVIEW EVIDENCE, shared by ghmerge and ghrelease so there is one definition.
//
// # Why it exists
//
// Green checks measure correctness, never whether anyone other than the author
// looked: coverage, mutation testing and fuzzing for panics all pass on a change
// that amplifies memory 872 times. The rule "have it reviewed adversarially
// before merging" lived in prose, and three releases shipped without it on
// 2026-11-30 and 2026-12-01 (go-hamadryad/hamadryad#18, go-fleettools/mutate#49,
// go-fleettools/fleettools#519). A rule that recurs is a gate (go-fleettools/
// fleettools#398). The default is to REQUIRE review: fail closed.
//
// # The rule (all of it, or refuse)
//
// --review <url> names a review or a comment of THIS pull request:
//
//   - https://github.com/{repo}/pull/{n}#pullrequestreview-{id}
//   - https://github.com/{repo}/pull/{n}#issuecomment-{id}
//   - https://github.com/{repo}/pull/{n}#discussion_r{id}
//
// and it counts only when
//
//  1. its body holds the pull request's FULL 40-hex head SHA, read from the API
//     by the caller and never retyped (a review of another commit proves
//     nothing about this one; an abbreviation is refused);
//  2. its body holds a STRUCTURED verdict line, exactly `Verdict: MERGE`,
//     `Verdict: MERGE-OK`, `Verdict: SOUND` or `Verdict: APPROVE` (upper case,
//     nothing else on the line). Free prose is never parsed for a verdict: "do
//     not MERGE", "not SOUND" and "2 DEFECTS, MERGE after fixes" all hold an
//     approving word. A `Verdict:` line with any other word refuses, DEFECT or
//     BLOCK anywhere in the body refuses (blocking wins), and so does a review
//     whose state is not APPROVED or COMMENTED (a PENDING review is visible to
//     its author only; CHANGES_REQUESTED and DISMISSED are not evidence);
//  3. its author is not the opener of the pull request (REQUIRED: an empty
//     opener refuses, fail closed) and not the author or committer of ANY
//     commit of it (pulls/N/commits, paginated, bounded); a null login counts as
//     not independent. Markdown markers before `Verdict:` are stripped, HTML
//     comments and indented code are ignored (fleettools#398). An AI
//     reviewer agent often posts under the SAME GitHub account as the author,
//     and then independence cannot be shown. That case, or a head commit whose
//     author has no GitHub account, is not a pass: with a body carrying the line
//     `Reviewed-by: <N> agent(s), <model(s)>` it is a WAIVER (Result.Unverified),
//     and the caller stamps it in public as "WITHOUT independent review"; without
//     that line it is refused. The line is an ATTESTATION, not a proof of
//     identity: anybody can type it. What the gate buys is that the lack of an
//     independent reviewer is written in public, with the commit named, and that
//     it can never be mistaken for a passed review.
//
// An unreadable review is UNREAD, never a pass: it has its own exit status
// (ExitUnread), because a 404 or a rate limit is not a verdict.
//
// --no-review "<why>" waives the gate: a reason, never a boolean, with no
// default; an empty one is refused. The waiver is stamped in public (a comment
// on the pull request for ghmerge, the release notes for ghrelease).
//
// # What it reads
//
// GitHub REST, "Get a review for a pull request" (GET
// /repos/{o}/{r}/pulls/{n}/reviews/{id}), "Get an issue comment" (GET
// /repos/{o}/{r}/issues/comments/{id}), "Get a review comment for a pull
// request" (GET /repos/{o}/{r}/pulls/comments/{id}) and "Get a commit" (GET
// /repos/{o}/{r}/commits/{sha}, whose author.login is null for a commit whose
// e-mail matches no account), opened 2026-12-01.
package reviewgate

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-gitsafe/gitsafe/waiver"
)

// errNoVerdict: a body with no `Verdict:` line at all (as opposed to a blocking one).
var errNoVerdict = errors.New("it holds no line `Verdict: MERGE|MERGE-OK|SOUND|APPROVE` (upper case, alone on its line)")

// ExitUnread is the exit status for a review that could not be read. It is
// distinct from refusal (1) and misuse (2), and from ghmerge's 3 and 4.
const ExitUnread = 5

// UnreadError says a read failed: the answer is not "no", it is "not obtained".
type UnreadError struct {
	What string
	Err  error
}

func (e *UnreadError) Error() string { return fmt.Sprintf("UNREAD: %s: %v", e.What, e.Err) }
func (e *UnreadError) Unwrap() error { return e.Err }

// IsUnread reports whether err is, or wraps, an UnreadError.
func IsUnread(err error) bool {
	var u *UnreadError
	return errors.As(err, &u)
}

// Result is what a passing review says, for the line the caller prints.
type Result struct {
	URL, Reviewer, HeadAuthor, Word string
	// Committer and Opener are the head commit's committer and the pull request's
	// opener, when known: the other accounts a reviewer must differ from.
	Committer, Opener string
	Attested          bool
	// Unverified: independence from the head author could not be shown, and a
	// Reviewed-by line stands in for it. The caller must stamp it (StampUnverified).
	Unverified bool
	// Agents > 0: the unverified review is backed by that many distinct per-agent
	// verdict comments (see agents.go); Model (code spans), Verdicts (their
	// canonical URLs) and HeadSHA complete the sentence.
	Agents         int
	Model, HeadSHA string
	Verdicts       []string
	// Superseded: canonical URLs of linked DEFECT or CHANGES comments that were bound to an
	// older head and answered by this review (same Reviewer-agent, current head).
	Superseded []string
}

func (r Result) String() string {
	s := r.base()
	if len(r.Superseded) > 0 {
		s += "; superseded stale DEFECT/CHANGES " + strings.Join(r.Superseded, " ")
	}
	return s
}

func (r Result) base() string {
	who := "by " + r.Reviewer + ", not the head author " + r.HeadAuthor
	if r.Unverified && r.Agents > 0 {
		return fmt.Sprintf("review %s: %s, verdict %s", r.URL, r.agentsClause(), r.Word)
	}
	if r.Unverified {
		who = "NOT independent (reviewer " + shown(r.Reviewer) + ", head author " + shown(r.HeadAuthor) +
			"): a Reviewed-by line, an attestation and not identity proof"
	}
	return fmt.Sprintf("review %s: %s, verdict %s", r.URL, who, r.Word)
}

func shown(login string) string {
	if login == "" {
		return "unknown"
	}
	return login
}

// StampUnverified is the public record of a review whose independence could not
// be shown, for a pass with Unverified set. verb is "Merged" or "Tagged".
func StampUnverified(verb string, r Result) string {
	s := stampUnverified(verb, r)
	if len(r.Superseded) > 0 {
		s += "; superseded stale DEFECT/CHANGES " + strings.Join(r.Superseded, " ") + " (bound to an older head, same Reviewer-agent, answered by a verdict on the head)"
	}
	return s
}

func stampUnverified(verb string, r Result) string {
	if r.Agents > 0 {
		return fmt.Sprintf("%s after review: the review %s is %s", verb, r.URL, r.agentsClause())
	}
	who := "the head commit's author is " + shown(r.HeadAuthor)
	if r.Committer != "" {
		who += ", its committer " + r.Committer
	}
	if r.Opener != "" {
		who += " and the pull request was opened by " + r.Opener
	}
	for _, l := range []string{r.HeadAuthor, r.Committer, r.Opener} {
		if l != "" && strings.EqualFold(l, r.Reviewer) {
			return fmt.Sprintf("%s WITHOUT independent review: review by the same account as the author (AI review attestation): the review %s is by %s and %s; "+
				"it carries a Reviewed-by line (an attestation, not identity proof)", verb, r.URL, shown(r.Reviewer), who)
		}
	}
	return fmt.Sprintf("%s WITHOUT independent review: the review %s is by %s and %s, "+
		"so a different reviewer cannot be shown; it carries a Reviewed-by line (an attestation, not identity proof)",
		verb, r.URL, shown(r.Reviewer), who)
}

var (
	approving = map[string]bool{"MERGE": true, "MERGE-OK": true, "SOUND": true, "APPROVE": true}
	blocking  = map[string]bool{"DEFECT": true, "BLOCK": true}
	// Reviewed-by: 2 agents, claude-opus-4, claude-sonnet-5 (also "agent", "agent(s)")
	attestation = regexp.MustCompile(`(?mi)^[ \t]*Reviewed-by:[ \t]*[1-9][0-9]*[ \t]+agents?(?:\(s\))?[ \t]*,[ \t]*\S`)
)

// Waiver validates a --no-review reason and returns it on one line. A reason
// holding a control or an invisible format character (zero-width space, bidi
// override...) is refused: it would read as empty or as something else.
func Waiver(reason string) (string, error) {
	one := strings.Join(strings.Fields(reason), " ")
	if one == "" {
		return "", errors.New("--no-review needs a reason; there is no default and an empty one is refused")
	}
	for _, r := range one {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", fmt.Errorf("--no-review: the reason holds the invisible character %U; write it in plain text", r)
		}
	}
	return one, nil
}

// Stamp is the public record of a waiver. verb is "Merged" or "Tagged". The
// reason is typed by a person and lands in a public comment or release notes, so
// it goes in a code span: an @mention, an issue reference or an HTML comment in
// it stays inert text.
func Stamp(verb, reason string) string {
	return fmt.Sprintf("%s WITHOUT review evidence (--no-review): %s", verb, codeSpan(reason))
}

// codeSpan wraps s in a Markdown code span whose fence is longer than any run of
// backticks inside it.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	return fence + " " + s + " " + fence
}

// Missing is the refusal for a command line with neither flag.
func Missing(tool string) string {
	return "no review evidence: pass --review <URL of a review or comment on this pull request that names " +
		"its full 40-character head SHA and holds a line `Verdict: MERGE|MERGE-OK|SOUND|APPROVE`, written by someone other " +
		"than the head commit's author (an AI review under the author's account adds a `Reviewed-by: <N> agent(s), <model(s)>` " +
		"line and is stamped WITHOUT independent review)>, " +
		"or --no-review \"<why>\" (stamped in public); " + tool + " fails closed"
}

type ref struct {
	kind string // review, comment, inline
	id   int64
}

// parse reads the URL of a review or comment of THIS pull request.
func parse(raw, repo string, number int) (ref, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	want := fmt.Sprintf("/%s/pull/%d", repo, number)
	switch {
	case err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com"):
		return ref{}, fmt.Errorf("--review %q is not an https://github.com%s#... URL", raw, want)
	case !strings.EqualFold(u.Path, want) && !strings.EqualFold(u.Path, fmt.Sprintf("/%s/issues/%d", repo, number)):
		return ref{}, fmt.Errorf("--review %q is not on %s#%d: a review of another pull request proves nothing here", raw, repo, number)
	}
	for _, k := range []struct{ prefix, kind string }{
		{"pullrequestreview-", "review"}, {"issuecomment-", "comment"}, {"discussion_r", "inline"},
	} {
		if s, ok := strings.CutPrefix(u.Fragment, k.prefix); ok {
			if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
				return ref{k.kind, id}, nil
			}
		}
	}
	return ref{}, fmt.Errorf("--review %q names no review or comment (want #pullrequestreview-<id>, #issuecomment-<id> or #discussion_r<id>)", raw)
}

type item struct {
	Body     string                 `json:"body"`
	State    string                 `json:"state"`
	IssueURL string                 `json:"issue_url"`
	PullURL  string                 `json:"pull_request_url"`
	User     struct{ Login string } `json:"user"`
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	fenceOpen   = regexp.MustCompile("^(`{3,}|~{3,})")
	// block is a heading marker or a list marker, which CommonMark lets precede
	// a line's content: `## Verdict: DEFECT`, `- Verdict: DEFECT`, `1. Verdict: ...`.
	block = regexp.MustCompile(`^(?:#{1,6}[ \t]+|[-+*][ \t]+|[0-9]{1,9}[.)][ \t]+)+`)
)

// commitPage is how many commits of a pull request one request lists, and
// maxCommitPages bounds the walk (GitHub lists at most 250 commits of a pull
// request, so ten pages of 100 is generous); a longer list is UNREAD, not a pass.
const (
	commitPage     = 100
	maxCommitPages = 10
)

// prLogins reads every commit of the pull request (GET /repos/{o}/{r}/pulls/{n}/commits,
// paginated) and returns the logins of all their authors and committers. unlinked
// is true when some author or committer is null: an e-mail that matches no account
// cannot be shown to differ from the reviewer.
func prLogins(get waiver.Getter, api, repo string, number int) (logins []string, shas map[string]bool, unlinked bool, err error) {
	shas = map[string]bool{}
	for page := 1; ; page++ {
		var list []struct {
			SHA       string                  `json:"sha"`
			Author    *struct{ Login string } `json:"author"`
			Committer *struct{ Login string } `json:"committer"`
		}
		if err := get(fmt.Sprintf("%s/repos/%s/pulls/%d/commits?per_page=%d&page=%d", api, repo, number, commitPage, page), &list); err != nil {
			return nil, nil, false, &UnreadError{"the pull request's commits", err}
		}
		for _, c := range list {
			if c.SHA != "" {
				shas[strings.ToLower(c.SHA)] = true
			}
			for _, a := range []*struct{ Login string }{c.Author, c.Committer} {
				if a == nil || a.Login == "" {
					unlinked = true
				} else {
					logins = append(logins, a.Login)
				}
			}
		}
		if len(list) < commitPage {
			return logins, shas, unlinked, nil
		}
		if page == maxCommitPages {
			return nil, nil, false, &UnreadError{"the pull request's commits", fmt.Errorf("more than %d commits", commitPage*maxCommitPages)}
		}
	}
}

// hexRuns are the maximal runs of hex digits of a lower-cased body.
var hexRuns = regexp.MustCompile(`[0-9a-f]+`)

// Check judges the review at raw for pull request number of repo, whose head
// commit is headSHA (read by the caller from the API). A nil error is a pass.
// An *UnreadError means a read failed; any other error is a refusal.
//
// opener is the login of whoever opened the pull request (the pull request's
// user) and is REQUIRED: the head commit's author is only the account whose
// public e-mail the commit carries, which its committer can set to anyone's, so
// a reviewer who is the opener, or the author or committer of ANY commit of the
// pull request, is not independent. An empty opener fails closed (a refusal): a
// caller that did not read it would otherwise get the weak check without a word.
func Check(get waiver.Getter, api, repo string, number int, headSHA, raw, opener string) (Result, error) {
	if !waiver.IsFullSHA(headSHA) {
		return Result{}, fmt.Errorf("%q is not a full 40-hex head SHA, so no review can name it", headSHA)
	}
	if strings.TrimSpace(opener) == "" {
		return Result{}, errors.New("the login of whoever opened the pull request is unknown, so the reviewer cannot be compared with it: refusing (fail closed)")
	}
	r, err := parse(raw, repo, number)
	if err != nil {
		return Result{}, err
	}
	var commit struct {
		Author    struct{ Login string } `json:"author"`
		Committer struct{ Login string } `json:"committer"`
	}
	if err := get(fmt.Sprintf("%s/repos/%s/commits/%s", api, repo, headSHA), &commit); err != nil {
		return Result{}, &UnreadError{"the head commit's author", err}
	}
	path := map[string]string{
		"review":  fmt.Sprintf("pulls/%d/reviews/%d", number, r.id),
		"comment": fmt.Sprintf("issues/comments/%d", r.id),
		"inline":  fmt.Sprintf("pulls/comments/%d", r.id),
	}[r.kind]
	var it item
	if err := get(fmt.Sprintf("%s/repos/%s/%s", api, repo, path), &it); err != nil {
		return Result{}, &UnreadError{"the review " + raw, err}
	}
	// The API's own word for where it sits, when it gives one.
	if (it.IssueURL != "" && !strings.HasSuffix(it.IssueURL, fmt.Sprintf("/issues/%d", number))) ||
		(it.PullURL != "" && !strings.HasSuffix(it.PullURL, fmt.Sprintf("/pulls/%d", number))) {
		return Result{}, fmt.Errorf("review %s is not on %s#%d", raw, repo, number)
	}
	// A PENDING review is visible to its author only; CHANGES_REQUESTED and
	// DISMISSED are not approvals. Comments carry no state; a review must.
	switch {
	case it.State == "APPROVED", it.State == "COMMENTED":
	case it.State == "" && r.kind != "review":
	default:
		return Result{}, fmt.Errorf("review %s has the state %q: only an APPROVED or COMMENTED review, public and submitted, is evidence", raw, it.State)
	}
	if err := sha(it.Body, headSHA); err != nil {
		return Result{}, fmt.Errorf("review %s: %w", raw, err)
	}
	word, err := verdict(it.Body, headSHA)
	if err != nil {
		return Result{}, fmt.Errorf("review %s: %w", raw, err)
	}
	res := Result{URL: raw, Reviewer: it.User.Login, HeadAuthor: commit.Author.Login, Word: word}
	res.Committer = commit.Committer.Login
	res.Opener = opener
	// Every account that could have written the change: a match with any of them
	// is a self-review, and a commit with no account at all cannot be shown to
	// differ from the reviewer.
	others, commits, unlinked, err := prLogins(get, api, repo, number)
	if err != nil {
		return Result{}, err // UNREAD commits: no supersede can be judged either
	}
	commits[headSHA] = true
	others = append(others, commit.Author.Login, commit.Committer.Login, opener)
	unlinked = unlinked || commit.Author.Login == "" || commit.Committer.Login == ""
	same := false
	for _, login := range others {
		same = same || (login != "" && strings.EqualFold(login, it.User.Login))
	}
	independent := !unlinked && it.User.Login != "" && !same
	switch {
	case independent:
	case attestation.MatchString(it.Body):
		res.Attested, res.Unverified = true, true
		res.HeadSHA = headSHA
		// Only the same-account case (the fleet's agents): a different login keeps
		// its classification and its stamp, which names the head author.
		if !same {
			break
		}
		if res, err = upgrade(get, api, repo, number, headSHA, raw, it.Body, commits, res); err != nil {
			return Result{}, err
		}
	case !same:
		return Result{}, fmt.Errorf("review %s: a commit of the pull request, or the reviewer, has no GitHub account, so \"not the author\" cannot be shown; "+
			"add a `Reviewed-by: <N> agent(s), <model(s)>` line (it is then stamped WITHOUT independent review)", raw)
	default:
		return Result{}, fmt.Errorf("review %s is written by %s, the author or committer of the head commit or the opener of the pull request: a self-review is not evidence "+
			"(an AI reviewer posting under the author's account adds a `Reviewed-by: <N> agent(s), <model(s)>` line, "+
			"and the merge is then stamped WITHOUT independent review)", raw, it.User.Login)
	}
	return res, nil
}

// sha refuses a body that does not hold the whole head SHA.
func sha(body, head string) error {
	short := false
	for _, run := range hexRuns.FindAllString(strings.ToLower(body), -1) {
		switch {
		case run == head:
			return nil
		case len(run) >= 7 && strings.HasPrefix(head, run):
			short = true
		}
	}
	if short {
		return fmt.Errorf("it names only an abbreviation of the head SHA; it must hold all 40 characters %s", head)
	}
	return fmt.Errorf("it does not hold the full head SHA %s (a review of another commit proves nothing about this one)", head)
}

// verdict returns the approving word of the structured `Verdict: WORD` line, or
// refuses. Prose is never read for a verdict: it holds approving words inside
// negations ("do not MERGE") and plurals ("2 DEFECTS, MERGE after fixes").
//
// Only a `Verdict:` line is read, so "the DEFECT of round 1 is fixed" and "the AES
// BLOCK size" are prose and refuse nothing; a Verdict line with any other value
// (DEFECT and BLOCK included) refuses. Lines in a fenced code block are quoted
// text, not the reviewer's, and a Markdown bold (`**Verdict:** SOUND`) is read as
// the plain line.
//
// A line may bind its verdict to a commit: `Verdict: MERGE-OK at <40-hex sha>`. The
// SHA must be the whole head SHA of the pull request (head); another SHA or an
// abbreviation refuses, naming both. Several lines must agree in word and, where
// bound, in SHA (a bare line binds nothing, so beside a bound line of the same
// word it agrees).
func verdict(body, head string) (string, error) {
	var word, firstRaw string
	for _, raw := range verdictRests(body) {
		rest, bound := splitVerdict(raw) // rest is the word; bound the SHA, "" when bare
		if blocking[rest] {
			return "", fmt.Errorf("its verdict is %s", rest)
		}
		if !approving[rest] {
			return "", fmt.Errorf("its verdict line %q is not one of MERGE, MERGE-OK, SOUND, APPROVE", clip("Verdict:"+raw))
		}
		if bound != "" && bound != strings.ToLower(head) {
			return "", fmt.Errorf("its verdict line %q is bound to %s, but the head SHA of the pull request is %s", clip("Verdict:"+raw), clip(bound), head)
		}
		// Every bound SHA now equals the head, so bound lines agree in SHA by construction.
		if firstRaw == "" {
			word, firstRaw = rest, raw
			continue
		}
		if rest != word {
			return "", fmt.Errorf("its verdict lines disagree: %q and %q", clip("Verdict:"+firstRaw), clip("Verdict:"+raw))
		}
	}
	if firstRaw == "" {
		return "", errNoVerdict
	}
	return word, nil
}

// Bound on the untrusted verdict text: a body larger than maxVerdictBody (GitHub
// caps a comment at 65536 characters, so none honest is) yields one non-approving
// value and is not parsed. Every line of a smaller body is parsed in full, however
// long, so no line can hide another; only quoted text is clipped.
const (
	maxVerdictBody = 1 << 20
	tooBig         = "<body too large>"
)

var boundSHA = regexp.MustCompile(`^([A-Z-]+) at ([0-9a-fA-F]+)$`)

// splitVerdict reads `WORD at HEX` into the word and the lower-case hex; anything
// else is returned whole as the word with no SHA, as before (so it is judged
// against the approving and blocking words unchanged).
func splitVerdict(raw string) (word, sha string) {
	if m := boundSHA.FindStringSubmatch(raw); m != nil {
		return m[1], strings.ToLower(m[2])
	}
	return raw, ""
}

// clip bounds a quoted line in an error message.
func clip(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

// onlyStale says every Verdict line of body is a DEFECT or a CHANGES, the two
// words a later verdict on the head may supersede (see supersedable): a comment
// that also carries a BLOCK (or any other word) is never superseded, whatever
// its order.
func onlyStale(body string) bool {
	rests := verdictRests(body)
	for _, raw := range rests {
		if rest, _ := splitVerdict(raw); rest != "DEFECT" && rest != "CHANGES" {
			return false
		}
	}
	return len(rests) > 0
}

// emphasis strips Markdown emphasis characters. It is built once: building it per
// line allocated gigabytes on a body of blank lines.
var emphasis = strings.NewReplacer("*", "", "_", "")

// verdictRests returns the value of each `Verdict:` line of body that is the
// reviewer's own (not fenced, indented or in an HTML comment), in order.
func verdictRests(body string) []string {
	if len(body) > maxVerdictBody {
		return []string{tooBig} // never read in part: a line left unread could hide a DEFECT
	}
	var rests []string
	var fence string // the opening fence run while inside a fenced code block
	body = htmlComment.ReplaceAllString(body, "")
	if i := strings.Index(body, "<!--"); i >= 0 {
		body = body[:i] // an unclosed comment hides the rest, as in CommonMark
	}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t\r")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		text := strings.TrimLeft(line, " ")
		if fence != "" {
			// A closing fence: the same character, at least as long, nothing after it.
			if indent <= 3 && strings.HasPrefix(text, fence) && strings.Trim(text, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if indent >= 4 || strings.HasPrefix(text, "\t") {
			continue // an indented code block, never a fence and never the reviewer's line
		}
		if m := fenceOpen.FindString(text); m != "" && !(m[0] == '`' && strings.Contains(text[len(m):], "`")) {
			fence = m
			continue
		}
		text = block.ReplaceAllString(text, "") // heading and list markers
		text = emphasis.Replace(text)
		rest, ok := strings.CutPrefix(strings.TrimSpace(text), "Verdict:")
		if !ok {
			continue
		}
		rests = append(rests, strings.Trim(rest, " \t"))
	}
	return rests
}
