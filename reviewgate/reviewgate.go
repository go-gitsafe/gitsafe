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
//  2. its body holds a verdict word, upper case, as a whole word: MERGE,
//     MERGE-OK, SOUND or APPROVE. DEFECT or BLOCK anywhere in the body, or a
//     review state of CHANGES_REQUESTED or DISMISSED, refuses, and a body that
//     holds both a blocking and an approving word is refused (blocking wins);
//  3. its author is not the author of the head commit, OR its body carries the
//     line `Reviewed-by: <N> agent(s), <model(s)>`. The second branch exists
//     because the reviews of this fleet are written by AI reviewer agents that
//     post under the SAME GitHub account as the author. It is an ATTESTATION,
//     not a proof of identity: anybody can type that line. What the gate buys
//     is that the author must write it, in public, with the commit named, and
//     that a missing review cannot be mistaken for a passed one.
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

	"github.com/go-gitsafe/gitsafe/waiver"
)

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
	Attested                        bool
}

func (r Result) String() string {
	who := "by " + r.Reviewer + ", not the head author " + r.HeadAuthor
	if r.Attested {
		who = "attested by " + r.Reviewer + " (a Reviewed-by line; an attestation, not identity proof)"
	}
	return fmt.Sprintf("review %s: %s, verdict %s", r.URL, who, r.Word)
}

var (
	approving = map[string]bool{"MERGE": true, "MERGE-OK": true, "SOUND": true, "APPROVE": true}
	blocking  = map[string]bool{"DEFECT": true, "BLOCK": true}
	// Reviewed-by: 2 agents, claude-opus-4, claude-sonnet-5 (also "agent", "agent(s)")
	attestation = regexp.MustCompile(`(?mi)^[ \t]*Reviewed-by:[ \t]*[1-9][0-9]*[ \t]+agents?(?:\(s\))?[ \t]*,[ \t]*\S`)
)

// Waiver validates a --no-review reason and returns it on one line.
func Waiver(reason string) (string, error) {
	one := strings.Join(strings.Fields(reason), " ")
	if one == "" {
		return "", errors.New("--no-review needs a reason; there is no default and an empty one is refused")
	}
	return one, nil
}

// Stamp is the public record of a waiver. verb is "Merged" or "Released".
func Stamp(verb, reason string) string {
	return fmt.Sprintf("%s WITHOUT review evidence (--no-review): %s", verb, reason)
}

// Missing is the refusal for a command line with neither flag.
func Missing(tool string) string {
	return "no review evidence: pass --review <URL of a review or comment on this pull request that names " +
		"its full 40-character head SHA and a verdict (MERGE, MERGE-OK, SOUND, APPROVE), written by someone other " +
		"than the head commit's author or carrying a `Reviewed-by: <N> agent(s), <model(s)>` line>, " +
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

// hexRuns are the maximal runs of hex digits of a lower-cased body.
var hexRuns = regexp.MustCompile(`[0-9a-f]+`)

// Check judges the review at raw for pull request number of repo, whose head
// commit is headSHA (read by the caller from the API). A nil error is a pass.
// An *UnreadError means a read failed; any other error is a refusal.
func Check(get waiver.Getter, api, repo string, number int, headSHA, raw string) (Result, error) {
	if !waiver.IsFullSHA(headSHA) {
		return Result{}, fmt.Errorf("%q is not a full 40-hex head SHA, so no review can name it", headSHA)
	}
	r, err := parse(raw, repo, number)
	if err != nil {
		return Result{}, err
	}
	var commit struct {
		Author struct{ Login string } `json:"author"`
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
	switch it.State {
	case "CHANGES_REQUESTED", "DISMISSED":
		return Result{}, fmt.Errorf("review %s has the state %s: a blocking review is not evidence", raw, it.State)
	}
	if err := sha(it.Body, headSHA); err != nil {
		return Result{}, fmt.Errorf("review %s: %w", raw, err)
	}
	word, err := verdict(it.Body)
	if err != nil {
		return Result{}, fmt.Errorf("review %s: %w", raw, err)
	}
	res := Result{URL: raw, Reviewer: it.User.Login, HeadAuthor: commit.Author.Login, Word: word}
	switch {
	case attestation.MatchString(it.Body):
		res.Attested = true
	case commit.Author.Login == "":
		return Result{}, fmt.Errorf("review %s: the head commit's author has no GitHub account, so \"not the author\" cannot be shown; "+
			"add a `Reviewed-by: <N> agent(s), <model(s)>` line", raw)
	case strings.EqualFold(it.User.Login, commit.Author.Login):
		return Result{}, fmt.Errorf("review %s is written by %s, the author of the head commit: a self-review is not evidence "+
			"(an AI reviewer posting under the author's account adds a `Reviewed-by: <N> agent(s), <model(s)>` line)", raw, it.User.Login)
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

// verdict returns the approving word, or refuses.
func verdict(body string) (string, error) {
	var word string
	for _, t := range strings.FieldsFunc(body, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) {
		switch {
		case blocking[t]:
			return "", fmt.Errorf("its verdict is %s", t)
		case approving[t] && word == "":
			word = t
		}
	}
	if word == "" {
		return "", errors.New("it holds no verdict word (MERGE, MERGE-OK, SOUND or APPROVE, upper case)")
	}
	return word, nil
}
