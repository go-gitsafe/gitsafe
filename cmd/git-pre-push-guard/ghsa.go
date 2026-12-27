package main

// judgeGHSA refuses a push to a PUBLIC GitHub repository whose new commits
// mention a GitHub Security Advisory id the advisory does not yet publish.
//
// The incident it answers: a message file shared between parallel sessions
// carried the commit message of a fix prepared in a private advisory fork into
// a public push. The id of an unpublished advisory is an embargoed fact.
//
// Sources opened before writing it:
//   - github/advisory-database README: the id is GHSA-xxxx-xxxx-xxxx, each x
//     one of 23456789cfghjmpqrvwx, all lowercase.
//   - GitHub REST "Repository security advisories": GET
//     /repos/{o}/{r}/security-advisories/{ghsa_id} answers 200, 403 or 404; the
//     body has `state` (published, closed, withdrawn, draft, triage) and a
//     nullable `published_at`; an unpublished advisory is readable only by a
//     security manager, an administrator or a collaborator of the advisory.
//     The page does not say whether a draft the caller cannot read is a 403 or
//     a 404, so BOTH, like any other failure, are read as "not published".
//   - GitHub REST "Global security advisories": GET /advisories/{ghsa_id}
//     answers 200 or 404; the body's `ghsa_id` and `published_at` (date-time)
//     are required and non-null, `withdrawn_at` is required and nullable.
//     The page does not say the endpoint serves only published advisories, so
//     a 200 counts only when its body names the id and carries published_at.
//
// Fail-closed, on purpose. The API is called only when an id is present, so a
// push without one never depends on the network. When one is present, a
// visibility that cannot be read, or an advisory that cannot be read, REFUSES:
// a draft looks exactly like a 404, and the cost of a false refusal is one
// environment variable, while the cost of a false pass is a disclosure that
// cannot be taken back. Private repositories (temporary advisory forks
// included) are allowed: that is where the text is meant to live. Git itself
// failing to list the commits refuses too.
//
// Places scanned: commit messages and headers, the stored commit object, added
// diff lines (binary and -diff files as text), the headers of each file diff
// (so a path), the message of an annotated tag, blobs and tree paths a ref
// reaches, and the pushed ref name, deleted ones included. Replace objects are
// ignored. The escape is GITSAFE_ALLOW_GHSA=1, exactly that value.
//
// The refusal names the commit and the line, never the id: printing it would
// put the embargoed fact in a transcript.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/ghauth"
	"github.com/go-gitsafe/gitsafe/protect"
)

// ghsaEscape lets one push through on purpose.
const ghsaEscape = "GITSAFE_ALLOW_GHSA"

// maxGHSAIds bounds the API lookups of one push (each costs up to two calls
// against the shared hourly budget, plus the organisation's advisory listing,
// read at most once per push for all ids: at most orgAdvisoryPages requests);
// more distinct ids than this is refused.
const maxGHSAIds = 20

// ghsaTotal is the deadline of ALL the GitHub network work of one push, on top
// of ghsaRequestTimeout for each request; exceeding it reads as unread.
const (
	ghsaTotal          = 30 * time.Second
	ghsaRequestTimeout = 15 * time.Second
	// ghsaMaxBody bounds a response body. An organisation listing page is
	// about 4 kB an entry measured (2026-12-10), so 100 entries are ~400 kB to
	// over 1 MiB with long descriptions; 8 MiB leaves a wide margin. A body
	// longer than this is an error, never a silently cut document.
	ghsaMaxBody = 8 << 20
)

var (
	// ghsaClock is time.Now; a var so the tests move the clock.
	ghsaClock = time.Now
	// ghsaDeadline is when the push's GitHub work must have ended; the zero
	// value means no limit (judgeGHSA always sets it).
	ghsaDeadline time.Time
)

// ghsaRemaining is how long the push's network work may still run, or false
// when the deadline has passed.
func ghsaRemaining() (time.Duration, bool) {
	if ghsaDeadline.IsZero() {
		return ghsaRequestTimeout, true
	}
	left := ghsaDeadline.Sub(ghsaClock())
	if left <= 0 {
		return 0, false
	}
	return min(left, ghsaRequestTimeout), true
}

// ghsaCall is ghsaAPI under the push's overall deadline.
func ghsaCall(path string) (int, http.Header, []byte, error) {
	if _, ok := ghsaRemaining(); !ok {
		return 0, nil, nil, errors.New(errTextDeadline)
	}
	return ghsaAPI(path)
}

// The texts by which a refusal tells the ways a request ends without an answer
// apart (the errors are built where they happen; TestRealAPIErrorTexts, in
// ghsa_cited_test.go, holds the real transport and ghsaCall to all three).
const (
	errTextDeadline = "deadline exceeded"
	errTextTimeout  = "request timed out"
	errTextTooLarge = "response too large"
)

// isTimeout is true for a transport error that is a timeout.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// objectID is a full SHA-1 or SHA-256 object name.
var objectID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

var ghsaPattern = regexp.MustCompile(`(?i)GHSA-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}`)

var ghsaName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ghsaAPI answers a GET of an api.github.com path (status, headers, body). A
// var so the tests use a fake; the real one reads the token FILE, never an
// environment variable.
var ghsaAPI = realGHSAAPI

var (
	ghsaBase      = "https://api.github.com"
	ghsaTokenPath = ghauth.DefaultPath
)

// realGHSAAPI takes a PATH (with its query) under ghsaBase, never a URL: the
// token goes to the API host only. It returns the response headers (the org
// listing is cursor-paginated through Link).
func realGHSAAPI(path string) (int, http.Header, []byte, error) {
	if !strings.HasPrefix(path, "/") {
		return 0, nil, nil, errors.New("not an API path")
	}
	tok, err := ghauth.Read(ghsaTokenPath())
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequest(http.MethodGet, ghsaBase+path, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	timeout, _ := ghsaRemaining()
	if timeout <= 0 {
		timeout = ghsaRequestTimeout
	}
	c := &http.Client{Timeout: timeout}
	resp, err := c.Do(req)
	if isTimeout(err) {
		return 0, nil, nil, errors.New(errTextTimeout)
	}
	if err != nil {
		return 0, nil, nil, fmt.Errorf("request failed")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, ghsaMaxBody+1))
	if err == nil && len(b) > ghsaMaxBody {
		return 0, nil, nil, errors.New(errTextTooLarge)
	}
	return resp.StatusCode, resp.Header, b, err
}

// githubHost is true for the spellings of GitHub's own hosts: github.com, its
// www and ssh. forms, a trailing dot, and an ssh-config alias that starts with
// "github.com-". Other aliases (gh-work) cannot be told from any host; the
// server-side secret scanning and review stand for those.
func githubHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h == "github.com" || h == "www.github.com" || h == "ssh.github.com" || strings.HasPrefix(h, "github.com-")
}

// githubRepo returns owner and repo of a github.com remote URL (https, ssh://
// or scp-like), and false for anything else.
func githubRepo(raw string) (string, string, bool) {
	owner, repo, ok, _ := githubRepoKind(raw)
	return owner, repo, ok
}

// githubRepoKind is githubRepo plus whether the HOST is GitHub's. A GitHub
// host whose path does not read as owner/repo (github.com/o//r, dot segments,
// which GitHub serves) is not a remote to wave through: the caller refuses.
func githubRepoKind(raw string) (owner, repo string, ok, github bool) {
	var path string
	// ext:: runs a command line that may reach GitHub in ways no parser reads.
	if strings.HasPrefix(raw, "ext::") && strings.Contains(strings.ToLower(raw), "github") {
		return "", "", false, true
	}
	// A remote-helper spelling (<helper>::<url>) wraps a URL git still reaches.
	if h, rest, cut := strings.Cut(raw, "::"); cut && !strings.ContainsAny(h, "/:@") {
		raw = rest
	}
	switch {
	case strings.Contains(raw, "://"):
		u, err := url.Parse(raw)
		if err != nil || !githubHost(u.Hostname()) {
			// A URL this parser cannot read, or spells the host with percent
			// escapes, may still reach GitHub: refuse when its authority names it.
			_, after, _ := strings.Cut(raw, "://")
			auth, _, _ := strings.Cut(after, "/")
			if dec, derr := url.PathUnescape(auth); derr != nil || strings.Contains(strings.ToLower(dec), "github") {
				return "", "", false, true
			}
			return "", "", false, false
		}
		path = u.Path
	default:
		host, p, _ := strings.Cut(raw, ":") // no colon: p is empty and fails below
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		host = strings.Trim(host, "[]")
		if !githubHost(host) {
			// gist.github.com and its kin: GitHub's, but not owner/repo.
			return "", "", false, strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".github.com")
		}
		path = p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, repo, found := strings.Cut(path, "/")
	if !found || !ghsaName.MatchString(owner) || !ghsaName.MatchString(repo) || owner == "." || owner == ".." || repo == "." || repo == ".." {
		return "", "", false, true
	}
	return owner, repo, true, true
}

// ghsaHit is one place an id appears; the id itself is kept for the lookup and
// never printed.
type ghsaHit struct {
	sha, where, id string
	// repo is "owner/repo" when the id was cited by an advisory URL
	// https://github.com/<owner>/<repo>/security/advisories/<id>, else "". It
	// only names where to ASK; it is never believed: the API answer decides.
	repo string
}

// ghsaURL matches an advisory URL; group 3 starts where ghsaPattern matches.
var ghsaURL = regexp.MustCompile(`(?i)https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/security/advisories/(GHSA-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4})`)

// ghsaIn returns the ids in text, with the 1-based line each is on and the
// "owner/repo" of the advisory URL that cites it ("" for a bare id). The id is
// normalised to GHSA- plus lowercase, the spelling the API documents.
func ghsaIn(text string) (lines []int, ids, repos []string) {
	for i, l := range strings.Split(text, "\n") {
		l = strings.ReplaceAll(l, "\x00", "") // UTF-16 text reads as the id once the NULs go
		cited := map[int]string{}             // start of the id -> owner/repo
		for _, m := range ghsaURL.FindAllStringSubmatchIndex(l, -1) {
			cited[m[6]] = l[m[2]:m[3]] + "/" + l[m[4]:m[5]]
		}
		for _, m := range ghsaPattern.FindAllStringIndex(l, -1) {
			lines = append(lines, i+1)
			ids = append(ids, "GHSA-"+strings.ToLower(l[m[0]+5:m[1]]))
			repos = append(repos, cited[m[0]])
		}
	}
	return lines, ids, repos
}

// ghsaHitsIn is every hit in text, named "<what> line N".
func ghsaHitsIn(sha, what, text string) []ghsaHit {
	var hits []ghsaHit
	ls, ids, repos := ghsaIn(text)
	for i := range ids {
		hits = append(hits, ghsaHit{sha, fmt.Sprintf("%s line %d", what, ls[i]), ids[i], repos[i]})
	}
	return hits
}

// addedLines keeps what a diff ADDS or names, remembering each line's number in
// the diff text: the content of every added line (also one that begins with
// "++", which only a hunk state tells from a header) and the "diff --git"
// header of each file, which carries its path.
func addedLines(diff string) string {
	var b strings.Builder
	inHunk := false
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --"):
			inHunk = false
			b.WriteString(l)
		case strings.HasPrefix(l, "@@"):
			inHunk = true
		case inHunk && strings.HasPrefix(l, "+"):
			b.WriteString(l[1:])
		}
		b.WriteString("\n")
	}
	return b.String()
}

// gitNoReplace runs git ignoring refs/replace, so a replacement cannot hide the
// commit that will really be pushed.
var gitNoReplace = func(args ...string) (string, error) {
	return gitOutput(append([]string{"--no-replace-objects"}, args...)...)
}

// maxRemoteTips bounds the refs of a remote used as exclusions; a remote with
// more is scanned in full (slower, never less strict).
var maxRemoteTips = 1000

// remoteTips asks the remote at url for its refs and returns those whose
// object this repository holds. Any failure, a refusal to answer or too many
// refs yields none: the caller then scans the whole history. It is a variable so
// tests need no network.
var remoteTips = func(url string) []string {
	a := askRemote(url)
	if a == nil {
		return nil
	}
	return a.held
}

// remoteAnswer is what asking a remote for its refs yielded: the tips this
// repository holds, how many distinct tips the remote advertised, and whether
// the whole list was read (the URL left as it is, git succeeded, not too many
// refs). Only a complete answer can say that the remote holds nothing more.
type remoteAnswer struct {
	held     []string
	total    int
	complete bool
}

// allHeld reports that the remote was read in full and every tip it advertises
// is in this repository: then the remote holds nothing this repository lacks.
// A nil answer (the URL rewritten, git failed, too many refs) holds nothing.
func (a *remoteAnswer) allHeld() bool {
	return a != nil && a.complete && len(a.held) == a.total
}

// askRemote is remoteTips with the facts the refusal-removed judge needs; nil
// means no usable answer. It is a variable so the judge's tests need no network.
var askRemote = func(url string) *remoteAnswer {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// ls-remote applies url.*.insteadOf to the URL again, so with a mirror for
	// fetches it would ask the mirror, not the repository being pushed to. The
	// answer has provenance only when git leaves the URL as it is.
	got := exec.CommandContext(ctx, "git", "--no-replace-objects", "ls-remote", "--get-url", "--", url)
	if gu, err := got.Output(); err != nil || strings.TrimSuffix(string(gu), "\n") != url {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "ls-remote", "--refs", "--", url)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	// A failed or timed-out run leaves nothing or a part of the list; a torn
	// line is no object name, and fewer exclusions only mean a wider scan. The
	// error still decides "complete", which is what lets a caller say the
	// remote holds nothing more.
	out, runErr := cmd.Output()
	var shas []string
	seen := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		sha, _, _ := strings.Cut(l, "\t")
		if objectID.MatchString(sha) && !seen[sha] {
			seen[sha] = true
			shas = append(shas, sha)
		}
	}
	if len(shas) > maxRemoteTips {
		return nil
	}
	chk := exec.CommandContext(ctx, "git", "--no-replace-objects", "cat-file", "--batch-check")
	chk.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	res, _ := chk.Output() // as above: a partial answer only narrows the exclusions
	var tips []string
	for _, l := range strings.Split(string(res), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && objectID.MatchString(f[0]) && (f[1] == "commit" || f[1] == "tag") {
			tips = append(tips, f[0]) // after "--not", so no "^"
		}
	}
	return &remoteAnswer{held: tips, total: len(shas), complete: runErr == nil}
}

// parseUpdates reads what git writes to a pre-push hook's stdin:
// "<local ref> <local sha> <remote ref> <remote sha>". The local ref may hold
// spaces (git push remote "HEAD@{0 seconds ago}:refs/heads/x" writes six
// fields), so the line is read from the right, as every judge reads it
// (protect.ParseAll). A non-blank line
// that cannot be read, or an input too long for the scanner, reports ok=false
// and the caller refuses; run has already refused it, whatever escape is set,
// before this judge runs.
func parseUpdates(refs []byte) (ups []protect.Update, ok bool) {
	return protect.ParseAll(bytes.NewReader(refs))
}

func judgeGHSA(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv(ghsaEscape) == "1" || len(args) < 2 {
		return 0
	}
	owner, repo, ok, github := githubRepoKind(args[1])
	if github && !ok {
		fmt.Fprintf(stderr, "\ngit: refusing to push — the GitHub remote's path does not read as owner/repo, so its visibility cannot be checked.\n")
		fmt.Fprintf(stderr, "  Use https://github.com/<owner>/<repo>.git, or if this really is meant:\n      %s=1 gitpush ...\n\n", ghsaEscape)
		return 1
	}
	if !ok {
		return 0
	}
	var hits []ghsaHit
	seenCommit := map[string]bool{}
	gitFailed := false
	var tips []string
	askedTips := false
	updates, parsed := parseUpdates(refs)
	if !parsed {
		gitFailed = true
	}
	for _, u := range updates {
		hits = append(hits, ghsaHitsIn(u.LocalSHA, "ref name", u.RemoteRef)...)
		// A deletion publishes no content, only the name read above: its local
		// object is the all-zero id, which git reports as no such object.
		// (a deletion's local object is the all-zero id, which "cat-file -e"
		// reports as missing, so the update is skipped below)
		t, err := gitNoReplace("cat-file", "-t", u.LocalSHA)
		if err != nil {
			// "cat-file -t" exits 128 for a missing object and for a fatal error
			// alike; "cat-file -e" exits 1 only for a missing one. An object git
			// does not have cannot be pushed, so it is skipped; any other
			// failure leaves the update unjudged: refuse.
			// An id that is not a full object name is no object git writes.
			var ee *exec.ExitError
			if _, eerr := gitNoReplace("cat-file", "-e", u.LocalSHA); objectID.MatchString(u.LocalSHA) && (!errors.As(eerr, &ee) || ee.ExitCode() != 1) {
				gitFailed = true
			}
			continue
		}
		if t != "commit" {
			// a tag (possibly of a tag), a blob or a tree: read what the ref
			// reaches. The commits listed below are those it peels to, none for
			// a blob or a tree.
			_, h := scanPeeled(u.LocalSHA, t, &gitFailed)
			hits = append(hits, h...)
		}
		// Only what git itself reports for this push is excluded: remote-tracking
		// refs carry no provenance (a remote may have been repointed since they
		// were written), so they are not trusted.
		revArgs := []string{"rev-list", u.LocalSHA, "--not"}
		if !u.Creating() {
			// the remote's old tip may be unknown here (a force push before a
			// fetch): try with it, then without it, and refuse if git still cannot say.
			out, err := gitNoReplace(append(revArgs, u.RemoteSHA)...)
			if err != nil {
				out, err = gitNoReplace(revArgs...)
			}
			if err != nil {
				gitFailed = true
				continue
			}
			hits = append(hits, scanCommits(out, seenCommit, &gitFailed)...)
			continue
		}
		// A push that creates the ref: what the remote itself reports as its
		// tips (asked of the URL being pushed to, so with provenance) is not
		// new. When the remote cannot be asked, everything is scanned.
		if !askedTips {
			tips, askedTips = remoteTips(args[1]), true // once per push, not per ref
		}
		out, err := gitNoReplace(append(revArgs, tips...)...)
		if err != nil && len(tips) > 0 {
			out, err = gitNoReplace(revArgs...)
		}
		if err != nil {
			gitFailed = true
			continue
		}
		hits = append(hits, scanCommits(out, seenCommit, &gitFailed)...)
	}
	if gitFailed {
		fmt.Fprintf(stderr, "\ngit: refusing to push — git could not list the new commits to check them for a security advisory id.\n")
		fmt.Fprintf(stderr, "  If this really is meant:\n      %s=1 gitpush ...\n\n", ghsaEscape)
		return 1
	}
	if len(hits) == 0 {
		return 0 // no id, no API call
	}
	ghsaDeadline = ghsaClock().Add(ghsaTotal)
	defer func() { ghsaDeadline = time.Time{} }() // never leaks into another call
	sib := &siblingCache{owner: owner}
	for _, h := range hits {
		sib.cite(h.id, h.repo)
	}
	private, err := repoIsPrivate(owner, repo)
	if err == nil && private {
		return 0
	}
	var bad []ghsaHit
	reason := ""
	switch {
	case err != nil:
		reason = "the repository's visibility could not be read, so it is treated as public"
		bad = hits
	default:
		known := map[string]bool{}
		for _, h := range hits {
			pub, seen := known[h.id]
			if !seen {
				if len(known) >= maxGHSAIds {
					fmt.Fprintf(stderr, "\ngit: refusing to push — more than %d distinct security advisory ids; not looking each up.\n", maxGHSAIds)
					fmt.Fprintf(stderr, "  If this really is meant:\n      %s=1 gitpush ...\n\n", ghsaEscape)
					return 1
				}
				pub = advisoryPublished(owner, repo, h.id, sib)
				known[h.id] = pub
			}
			if !pub {
				bad = append(bad, h)
			}
		}
		reason = "each advisory below does not read as published"
	}
	if len(bad) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — %d place(s) name a security advisory id, and %s.\n\n", len(bad), reason)
	for _, h := range bad {
		fmt.Fprintf(stderr, "      commit %s, %s\n", h.sha, h.where)
	}
	// what each cited repository answered, without the id
	shown := map[string]bool{}
	for _, h := range bad {
		for _, w := range sib.why[h.id] {
			if !shown[w] {
				shown[w] = true
				fmt.Fprintf(stderr, "\n  cited advisory URL: %s", redactIDs(w))
			}
		}
	}
	fmt.Fprintf(stderr, "\n\n  The id of an unpublished advisory is embargoed. A draft looks like a 404\n")
	fmt.Fprintf(stderr, "  to this check, so an unreadable advisory is refused too. The id is not\n")
	fmt.Fprintf(stderr, "  printed here on purpose. Reword the commit, or publish the advisory first.\n\n")
	fmt.Fprintf(stderr, "  If this really is meant:\n")
	fmt.Fprintf(stderr, "      %s=1 gitpush ...\n\n", ghsaEscape)
	return 1
}

// maxPeel bounds a chain of tags, maxTreeBlobs the blobs read under a tree.
const (
	maxPeel      = 20
	maxTreeBlobs = 2000
)

// scanPeeled reads what a ref reaches when it is not a commit: each tag message
// along a chain of tags, then the target, a blob's content or a tree's paths and
// blobs. It returns the type of the final target and the hits; the caller lists
// the commits when that type is "commit". It sets *failed when git cannot say.
func scanPeeled(sha, typ string, failed *bool) (string, []ghsaHit) {
	var hits []ghsaHit
	add := func(what, text string) {
		hits = append(hits, ghsaHitsIn(sha, what, text)...)
	}
	cur := sha
	for depth := 0; typ == "tag"; depth++ {
		body, err := gitNoReplace("cat-file", "-p", cur)
		if err != nil || depth >= maxPeel {
			*failed = true
			return typ, hits
		}
		add("tag object", body)
		first, _, _ := strings.Cut(body, "\n")
		next := strings.TrimPrefix(first, "object ")
		// A tag with no valid object line, or whose target is unreadable,
		// cannot be followed: refuse. (A tagged blob would otherwise pass
		// unread, since no rev-list follows it.)
		t := ""
		if first != next && objectID.MatchString(next) { // never hand git a free-form word
			t, _ = gitNoReplace("cat-file", "-t", next) // a failed lookup prints no type
		}
		if t == "" {
			*failed = true
			return typ, hits
		}
		cur, typ = next, t
	}
	switch typ {
	case "blob":
		if body, err := gitNoReplace("cat-file", "-p", cur); err == nil {
			add("tagged blob", body)
		} else {
			*failed = true
		}
	case "tree":
		out, err := gitNoReplace("ls-tree", "-r", "-t", "-z", cur)
		if err != nil {
			*failed = true
			return typ, hits
		}
		entries := strings.Split(out, "\x00")
		if len(entries) > maxTreeBlobs {
			*failed = true
			return typ, hits
		}
		for _, e := range entries {
			meta, path, _ := strings.Cut(e, "\t") // the last, empty entry has no tab
			add("tagged tree path", path)
			if f := strings.Fields(meta); len(f) == 3 && f[1] == "blob" {
				if body, err := gitNoReplace("cat-file", "-p", f[2]); err == nil {
					add("tagged tree blob", body)
				} else {
					*failed = true
				}
			}
		}
	}
	return typ, hits
}

// scanCommits reads the message and the diff of each commit in the rev-list
// output not yet seen, and sets *failed when git cannot show one of them.
func scanCommits(out string, seen map[string]bool, failed *bool) []ghsaHit {
	var hits []ghsaHit
	for _, sha := range strings.Fields(out) {
		if seen[sha] {
			continue
		}
		seen[sha] = true
		if msg, err := gitNoReplace("show", "-s", "--format=%B", sha); err == nil {
			hits = append(hits, ghsaHitsIn(sha, "message", msg)...)
		} else {
			*failed = true
		}
		if raw, err := gitNoReplace("cat-file", "commit", sha); err == nil {
			// the object as stored: the headers (author and committer names
			// and emails, signature) and the message bytes, which "show" may
			// re-encode or cut at a NUL before the text above is read
			head, body, _ := strings.Cut(raw, "\n\n")
			for what, text := range map[string]string{"header": head, "stored message": body} {
				hits = append(hits, ghsaHitsIn(sha, what, text)...)
			}
		} else {
			*failed = true
		}
		if diff, err := gitNoReplace("diff-tree", "--root", "-m", "-p", "-U0", "--text", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--no-commit-id", sha); err == nil {
			hits = append(hits, ghsaHitsIn(sha, "diff", addedLines(diff))...)
		} else {
			*failed = true
		}
		// -p prints no entry whose tree holds no blob: name every entry.
		if names, err := gitNoReplace("diff-tree", "--root", "-m", "-r", "-t", "--name-only", "-z", "--ignore-submodules=none", "--no-commit-id", sha); err == nil {
			hits = append(hits, ghsaHitsIn(sha, "path", names)...)
		} else {
			*failed = true
		}
	}
	return hits
}

func repoIsPrivate(owner, repo string) (bool, error) {
	st, _, body, err := ghsaCall("/repos/" + owner + "/" + repo)
	if err != nil || st != http.StatusOK {
		return false, fmt.Errorf("status %d", st)
	}
	var v struct {
		Private    *bool  `json:"private"`
		Visibility string `json:"visibility"`
	}
	if json.Unmarshal(body, &v) != nil || (v.Private == nil && v.Visibility == "") {
		return false, fmt.Errorf("unreadable")
	}
	if v.Visibility == "private" || v.Visibility == "internal" {
		return true, nil
	}
	return v.Private != nil && *v.Private, nil
}

// errGlobalUnproved is a 200 from the global database whose body does not
// prove publication: it is an error, so it is neither "published" nor the
// clean 404 that would let a sibling listing answer.
var errGlobalUnproved = errors.New("global advisory answer names another id or no published_at")

// globalAdvisoryCall asks the global database for id. A 200 is where the
// answer starts, not the answer: the body must name the id asked for and carry
// the published_at the schema requires. A withdrawn advisory keeps it
// (withdrawn_at is set beside it): it was public. Any other 200 comes back as
// errGlobalUnproved.
func globalAdvisoryCall(id string) (int, error) {
	st, _, body, err := ghsaCall("/advisories/" + id)
	if err != nil || st != http.StatusOK {
		return st, err
	}
	var g struct {
		GHSAID      string  `json:"ghsa_id"`
		PublishedAt *string `json:"published_at"`
	}
	if json.Unmarshal(body, &g) != nil || !namesID(g.GHSAID, id) || !publishedAtSet(g.PublishedAt) {
		return st, errGlobalUnproved
	}
	return st, nil
}

// advisoryPublished is true only on positive evidence: the repository's own
// advisory is published, the global database answers for the id with a
// published_at, or the id is listed
// as published among the advisories of a sibling repository of the same
// organisation (only after a clean 404 from the global database). Anything
// else, a 403 and a 404 included, is "not published". sib carries the
// organisation listing across the ids of one push (nil: a fresh one).
func advisoryPublished(owner, repo, id string, sib *siblingCache) bool {
	if sib == nil {
		sib = &siblingCache{owner: owner}
	}
	sib.repo = repo
	if st, _, body, err := ghsaCall("/repos/" + owner + "/" + repo + "/security-advisories/" + id); err == nil && st == http.StatusOK {
		var v struct {
			GHSAID      string  `json:"ghsa_id"`
			PublishedAt *string `json:"published_at"`
		}
		if json.Unmarshal(body, &v) == nil && namesID(v.GHSAID, id) && publishedAtSet(v.PublishedAt) {
			return true
		}
	}
	st, err := globalAdvisoryCall(id)
	if err == nil && st == http.StatusOK {
		return true
	}
	// Only a clean 404 from the global database leaves room for a sibling
	// repository's published advisory; any other answer stays unread.
	if err == nil && st == http.StatusNotFound {
		return sib.published(id)
	}
	return false
}
