package ghbudget

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Call is one line of the ledger: one GitHub response, who asked, what it cost.
//
// ⛔ Token is a Fingerprint, never a token. ReadLedger refuses a line whose
// Token is not exactly that shape, so a hand-written or corrupted line cannot
// carry one onto a screen.
type Call struct {
	At      time.Time `json:"at"`
	Session string    `json:"session,omitempty"` // CLAUDE_CODE_SESSION_ID; empty = not a session (Renovate, cron, a human)
	Program string    `json:"program,omitempty"` // base name of os.Args[0]
	Method  string    `json:"method"`
	Route   string    `json:"route"` // templated path, never the query
	Status  int       `json:"status"`
	Reading           // the x-ratelimit-* headers of the response, zero when it carried none
	// Secondary is true for a 403/429 that is not the primary limit: it carries
	// retry-after, or it is a 429 with budget left. The body is never read, so a
	// secondary limit answered without those headers is not seen here.
	Secondary bool   `json:"secondary,omitempty"`
	Token     string `json:"token,omitempty"` // Fingerprint of the bearer token, empty when none was sent
}

const (
	// ledgerRotateAt is the size at which the ledger moves to ".1" (replacing
	// the previous one), so it holds at most about twice this on disk.
	ledgerRotateAt = 1 << 20
	// maxLine bounds one line on read and on write.
	maxLine = 4096 // also under PIPE_BUF, so an O_APPEND write is one atomic append
	// DefaultMaxBytes is what ReadLedger reads when asked for no bound.
	DefaultMaxBytes = 4 << 20
	// SessionEnv is the variable agentsync already reads to name a session.
	SessionEnv = "CLAUDE_CODE_SESSION_ID"
)

// DefaultLedgerPath is $XDG_STATE_HOME/ghbudget/calls.jsonl, else
// ~/.local/state/ghbudget/calls.jsonl (durable state, not a cache and not a
// temp dir). Empty when no home directory can be found, in which case Recorder
// records nothing.
func DefaultLedgerPath() string {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "ghbudget", "calls.jsonl")
	}
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return ""
	}
	return filepath.Join(h, ".local", "state", "ghbudget", "calls.jsonl")
}

// Recorder wraps next so that every response appends one Call to ledgerPath.
// An empty ledgerPath records nothing. A failure to write NEVER changes the
// caller's result: the response and the error come back exactly as next
// returned them, and the body is never read.
//
// Concurrency: lines are appended with one O_APPEND write each, so concurrent
// processes interleave whole lines. Rotation is a rename and is racy by design
// (two processes may rotate at once and drop the older half); the loss is
// bounded by the file's size and the ledger is a diagnostic, not an audit log.
func Recorder(next http.RoundTripper, ledgerPath string) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	prog := ""
	if len(os.Args) > 0 {
		prog = filepath.Base(os.Args[0])
	}
	return &recorder{next: next, path: ledgerPath, session: os.Getenv(SessionEnv), program: prog, now: time.Now}
}

type recorder struct {
	next             http.RoundTripper
	path             string
	session, program string
	now              func() time.Time
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.next.RoundTrip(req)
	if err != nil || resp == nil || r.path == "" {
		return resp, err
	}
	at := r.now()
	c := Call{
		At:      at.UTC(),
		Session: clip(r.session, 64),
		Program: clip(r.program, 64),
		Method:  clip(req.Method, 16),
		Route:   Route(req.URL),
		Status:  resp.StatusCode,
		Token:   Fingerprint(bearer(req.Header.Get("Authorization"))),
	}
	if rd, ok := FromHeaders(resp.Header, at); ok {
		c.Reading = rd
	}
	c.Secondary = (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		(resp.Header.Get("Retry-After") != "" || (resp.StatusCode == http.StatusTooManyRequests && c.Remaining > 0))
	_ = appendCall(r.path, c) // a ledger that cannot be written is a missing diagnostic, not a failed call
	return resp, nil
}

// bearer extracts the credential of an Authorization header ("Bearer x",
// "token x") for fingerprinting only.
func bearer(h string) string {
	if _, v, ok := strings.Cut(strings.TrimSpace(h), " "); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func clip(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}

var (
	allDigits = regexp.MustCompile(`^[0-9]+$`)
	hexSHA    = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	// plainSegment is what a literal endpoint word looks like; anything else
	// (percent-decoded text, spaces, a '?') is an identifier or a search term.
	plainSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Route templates a request URL's path: identifiers become placeholders, so
// "/repos/go-gitsafe/gitsafe/pulls/195" is "/repos/{o}/{r}/pulls/{n}". It never
// includes the query string (it can carry search terms) or the host, and what
// follows a branch, tag, path or ref collapses into one placeholder because a
// branch or file name can be as private as a search term.
func Route(u *url.URL) string {
	if u == nil {
		return ""
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	var out []string
	for i := 0; i < len(segs); i++ {
		s := segs[i]
		switch {
		case s == "":
			continue
		case s == "repos" && i+1 < len(segs):
			out = append(out, "repos", "{o}")
			if i+2 < len(segs) {
				out = append(out, "{r}")
			}
			i += 2
			continue
		case (s == "orgs" || s == "users" || s == "teams") && i+1 < len(segs):
			out = append(out, s, "{"+strings.TrimSuffix(s, "s")+"}")
			i++
			continue
		case s == "contents" || s == "compare" || s == "ref" || s == "refs" || s == "matching-refs":
			// everything after names a file or a ref
			out = append(out, s)
			if i+1 < len(segs) {
				out = append(out, "{path}")
			}
			return "/" + strings.Join(out, "/")
		case s == "branches" || s == "tags" || s == "trees" || s == "blobs":
			out = append(out, s)
			if i+1 < len(segs) {
				out = append(out, "{x}")
				i++
			}
			continue
		case allDigits.MatchString(s):
			out = append(out, "{n}")
		case hexSHA.MatchString(s):
			out = append(out, "{sha}")
		case len(s) > 40 || !plainSegment.MatchString(s):
			out = append(out, "{x}")
		default:
			out = append(out, s)
		}
	}
	r := "/" + strings.Join(out, "/")
	if len(r) > 256 {
		r = r[:256]
	}
	return strings.ToValidUTF8(r, "")
}

// appendCall writes one line, rotating first when the file is large. The file
// is created 0600 (and narrowed to it if it already was wider) inside a 0700
// directory; a symlink at the path is refused.
func appendCall(path string, c Call) error {
	line, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(line) >= maxLine {
		return nil // a line that could not be appended atomically is not worth tearing others for
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return os.ErrInvalid
		}
		if fi.Size() >= ledgerRotateAt {
			_ = os.Rename(path, path+".1")
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Mode().Perm()&0o077 != 0 {
		_ = f.Chmod(0o600)
	}
	_, err = f.Write(line)
	return err
}

var fingerprintRE = regexp.MustCompile(`^[0-9a-f]{8}$`)

// ReadLedger reads the calls recorded at or after since (zero = all), oldest
// first, from the rotated file (path+".1") and then path. At most maxBytes are
// read in all (<= 0 means DefaultMaxBytes), taking the NEWEST bytes: the tail of
// the current file first, then what remains of the rotated one. A line that is
// not a valid Call (torn by a crash or a race, over-long, with a Token that is
// not a fingerprint, or numbers out of range) is counted in torn, never an
// error. A missing file is an empty ledger, not an error: the caller says
// "ledger empty", never "0 calls spent".
func ReadLedger(path string, since time.Time, maxBytes int64) (calls []Call, torn int, err error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	cur, err1 := tail(path, maxBytes)
	if err1 != nil && !os.IsNotExist(err1) {
		return nil, 0, err1
	}
	old, err2 := tail(path+".1", maxBytes-int64(len(cur)))
	if err2 != nil && !os.IsNotExist(err2) {
		return nil, 0, err2
	}
	for _, buf := range [][]byte{old, cur} {
		for _, ln := range bytes.Split(buf, []byte{'\n'}) {
			if len(bytes.TrimSpace(ln)) == 0 {
				continue
			}
			c, ok := parseCall(ln)
			if !ok {
				torn++
				continue
			}
			if !since.IsZero() && c.At.Before(since) {
				continue
			}
			calls = append(calls, c)
		}
	}
	return calls, torn, nil
}

// tail returns the last n bytes of a regular file, starting at a line boundary
// (the partial first line of a cut is dropped, and not counted as torn: it was
// never read whole).
func tail(path string, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	off := int64(0)
	if fi.Size() > n {
		off = fi.Size() - n
	}
	buf, err := io.ReadAll(io.NewSectionReader(f, off, n))
	if err != nil {
		return nil, err
	}
	if off > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			buf = nil
		}
	}
	return buf, nil
}

func parseCall(ln []byte) (Call, bool) {
	var c Call
	if len(ln) >= maxLine*2 || json.Unmarshal(ln, &c) != nil {
		return Call{}, false
	}
	if c.At.IsZero() || c.Status < 0 || c.Status > 999 ||
		(c.Token != "" && !fingerprintRE.MatchString(c.Token)) ||
		c.Limit < 0 || c.Limit > maxCount || c.Used < 0 || c.Used > maxCount || c.Remaining < 0 || c.Remaining > maxCount ||
		len(c.Session) > 64 || len(c.Program) > 64 || len(c.Method) > 16 || len(c.Route) > 256 || len(c.Resource) > 40 {
		return Call{}, false
	}
	return c, true
}
