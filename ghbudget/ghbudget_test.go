package ghbudget

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/ghauth"
)

func hdr(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

func TestFromHeaders(t *testing.T) {
	local := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	full := hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "4990", "X-RateLimit-Used", "10",
		"X-RateLimit-Reset", "1795000000", "X-RateLimit-Resource", "core")
	r, ok := FromHeaders(full, local)
	want := Reading{Resource: "core", Limit: 5000, Used: 10, Remaining: 4990, Reset: time.Unix(1795000000, 0).UTC(), ObservedAt: local, Source: SourceHeaders}
	if !ok || r != want {
		t.Fatalf("full: %+v %v, want %+v", r, ok, want)
	}

	// used is derived when absent.
	h := full.Clone()
	h.Del("X-RateLimit-Used")
	if r, ok := FromHeaders(h, local); !ok || r.Used != 10 {
		t.Errorf("derived used: %+v %v", r, ok)
	}

	// A skewed local clock: GitHub's Date wins.
	h = full.Clone()
	h.Set("Date", "Sun, 29 Nov 2026 09:00:00 GMT")
	if r, _ := FromHeaders(h, local); !r.ObservedAt.Equal(time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("ObservedAt = %v, want the Date header", r.ObservedAt)
	}

	// A resource name that is not one reads as unnamed, not as injected text.
	h = full.Clone()
	h.Set("X-RateLimit-Resource", "core\x1b[31m")
	if r, ok := FromHeaders(h, local); !ok || r.Resource != "" {
		t.Errorf("hostile resource: %+v %v", r, ok)
	}

	bad := map[string]http.Header{
		"no headers":         {},
		"missing limit":      hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "1795000000"),
		"missing remaining":  hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Reset", "1795000000"),
		"missing reset":      hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "1"),
		"negative remaining": hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "-1", "X-RateLimit-Reset", "1795000000"),
		"remaining > limit":  hdr("X-RateLimit-Limit", "5", "X-RateLimit-Remaining", "6", "X-RateLimit-Reset", "1795000000"),
		"huge limit":         hdr("X-RateLimit-Limit", "99999999999999999999", "X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "1795000000"),
		"limit past 2^24":    hdr("X-RateLimit-Limit", "16777217", "X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "1795000000"),
		"reset 0":            hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "0"),
		"reset far future":   hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "9223372036854775807"),
		"used not a number":  hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "1", "X-RateLimit-Reset", "1795000000", "X-RateLimit-Used", "x"),
	}
	for name, h := range bad {
		if r, ok := FromHeaders(h, local); ok {
			t.Errorf("%s: read %+v, want not ok", name, r)
		}
	}

	// Remaining 0 is a real zero, not "missing".
	h = hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1795000000")
	if r, ok := FromHeaders(h, local); !ok || r.Remaining != 0 || r.Used != 5000 {
		t.Errorf("exhausted: %+v %v", r, ok)
	}
}

const sampleRL = `{"resources":{
 "core":{"limit":5000,"used":12,"remaining":4988,"reset":1795000000},
 "graphql":{"limit":5000,"used":0,"remaining":5000,"reset":1795000100},
 "search":{"limit":30,"used":1,"remaining":29,"reset":1795000200},
 "broken":{"limit":5000,"used":0,"reset":1795000300},
 "negative":{"limit":5000,"used":-1,"remaining":1,"reset":1795000300}},
 "rate":{"limit":5000,"used":12,"remaining":4988,"reset":1795000000}}`

func TestReadRateLimit(t *testing.T) {
	var reqs []string
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.RequestURI())
		auth = r.Header.Get("Authorization")
		w.Header().Set("Date", "Sun, 29 Nov 2026 09:00:00 GMT")
		fmt.Fprint(w, sampleRL)
	}))
	defer srv.Close()
	rs, err := ReadRateLimit(context.Background(), srv.Client(), srv.URL+"/", "tok-secret")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reqs, []string{"GET /rate_limit"}) || auth != "Bearer tok-secret" {
		t.Errorf("requests %v, auth %q", reqs, auth)
	}
	at := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	want := []Reading{
		{Resource: "core", Limit: 5000, Used: 12, Remaining: 4988, Reset: time.Unix(1795000000, 0).UTC(), ObservedAt: at, Source: SourceRateLimit},
		{Resource: "graphql", Limit: 5000, Used: 0, Remaining: 5000, Reset: time.Unix(1795000100, 0).UTC(), ObservedAt: at, Source: SourceRateLimit},
		{Resource: "search", Limit: 30, Used: 1, Remaining: 29, Reset: time.Unix(1795000200, 0).UTC(), ObservedAt: at, Source: SourceRateLimit},
	}
	if !reflect.DeepEqual(rs, want) {
		t.Errorf("got %+v\nwant %+v", rs, want)
	}
}

func TestReadRateLimitRefusals(t *testing.T) {
	const token = "ghp_supersecret0123456789"
	for _, c := range []struct {
		name   string
		status int
		hdr    map[string]string
		body   string
		want   string
	}{
		{"not found", 404, nil, `{}`, "answered 404"},
		{"server error", 500, nil, `{}`, "answered 500"},
		{"forbidden with retry-after", 403, map[string]string{"Retry-After": "30"}, `{"message":"You have exceeded a secondary rate limit"}`, "answered 403"},
		{"unauthorized", 401, nil, `{"message":"Bad credentials"}`, "answered 401"},
		{"not json", 200, nil, `<html>`, "reading /rate_limit"},
		{"wrong type in a repeated key", 200, nil, `{"resources":{"core":{"limit":1,"used":0,"remaining":1,"reset":1795000000,"remaining":"many"}}}`, "reading /rate_limit"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for k, v := range c.hdr {
				w.Header().Set(k, v)
			}
			w.WriteHeader(c.status)
			fmt.Fprint(w, c.body)
		}))
		rs, err := ReadRateLimit(context.Background(), srv.Client(), srv.URL, token)
		srv.Close()
		if err == nil || rs != nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), token) {
			t.Errorf("%s: %v, %v", c.name, rs, err)
		}
	}
	// 403 keeps the sentence and the instant of ghauth.Refused.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(403)
		fmt.Fprint(w, `{"message":"You have exceeded a secondary rate limit"}`)
	}))
	defer srv.Close()
	_, err := ReadRateLimit(context.Background(), srv.Client(), srv.URL, token)
	var ref *ghauth.Refusal
	if !errors.As(err, &ref) || !ref.Again || ref.Wait != 30*time.Second {
		t.Errorf("the refusal's instant is lost: %v", err)
	}
}

// failing is a transport whose error quotes the request, as net/http's can.
type failing struct{ token string }

func (f failing) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial failed for Authorization: Bearer " + f.token)
}

func TestReadRateLimitTransportErrorNeverQuotesTheToken(t *testing.T) {
	_, err := ReadRateLimit(context.Background(), &http.Client{Transport: failing{"ghp_abc"}}, "http://x", "ghp_abc")
	if err == nil || strings.Contains(err.Error(), "ghp_abc") {
		t.Fatalf("err = %v", err)
	}
	if _, err := ReadRateLimit(context.Background(), nil, "http://\x7f", "t"); err == nil {
		t.Error("a bad base URL was accepted")
	}
}

func TestFingerprint(t *testing.T) {
	// SHA-256("abc") = ba7816bf...
	if got := Fingerprint("abc"); got != "ba7816bf" {
		t.Errorf("Fingerprint(abc) = %q", got)
	}
	if Fingerprint("") != "" {
		t.Error("an empty token has a fingerprint")
	}
	if Fingerprint("a") == Fingerprint("b") {
		t.Error("two tokens, one fingerprint")
	}
}

func TestFleetSpend(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	h := time.Hour
	for _, c := range []struct {
		name  string
		used  int64
		reset time.Time
		job   time.Duration
		want  int64
	}{
		{"reset past", 100, now.Add(-time.Second), h, 0},
		{"no job", 100, now.Add(h), 0, 0},
		{"nothing used", 0, now.Add(h), h, 0},
		// 30 min into the window, 30 used: 1/min; a 10 min job: 10.
		{"steady", 30, now.Add(30 * time.Minute), 10 * time.Minute, 10},
		// the job outlasts the window: only the part before the reset counts.
		{"capped by reset", 30, now.Add(30 * time.Minute), 2 * h, 30},
		// 2 min into the window the elapsed time is raised to 10 min.
		{"early window", 100, now.Add(58 * time.Minute), 10 * time.Minute, 100},
		{"absurd used", 1 << 40, now.Add(30 * time.Minute), h, 1 << 20},
	} {
		if got := FleetSpend(c.used, c.reset, now, c.job); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestRoute(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com/repos/go-gitsafe/gitsafe/pulls/195?token=x&q=secret":                   "/repos/{o}/{r}/pulls/{n}",
		"https://api.github.com/repos/o/r/commits/463a3ff4b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6/check-runs": "/repos/{o}/{r}/commits/{sha}/check-runs",
		"https://api.github.com/repos/o/r/contents/dir/secret-name.txt":                                "/repos/{o}/{r}/contents/{path}",
		"https://api.github.com/repos/o/r/git/ref/heads/feature/private":                               "/repos/{o}/{r}/git/ref/{path}",
		"https://api.github.com/repos/o/r/branches/my-private-branch/protection":                       "/repos/{o}/{r}/branches/{x}/protection",
		"https://api.github.com/repos/o/r/releases/tags/v1.2.3":                                        "/repos/{o}/{r}/releases/tags/{x}",
		"https://api.github.com/orgs/acme/repos":                                                       "/orgs/{org}/repos",
		"https://api.github.com/users/someone":                                                         "/users/{user}",
		"https://api.github.com/rate_limit":                                                            "/rate_limit",
		"https://api.github.com/search/issues?q=secret+words":                                          "/search/issues",
		"https://api.github.com/repos/o":                                                               "/repos/{o}",
		"https://api.github.com/":                                                                      "/",
	} {
		u, err := url.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := Route(u); got != want {
			t.Errorf("Route(%s) = %q, want %q", in, got, want)
		}
	}
	if Route(nil) != "" {
		t.Error("nil URL")
	}
	u := &url.URL{Path: "/" + strings.Repeat("a/", 400)}
	if got := Route(u); len(got) > 256 {
		t.Errorf("unbounded route of %d bytes", len(got))
	}
	long := &url.URL{Path: "/x/" + strings.Repeat("y", 100)}
	if got := Route(long); got != "/x/{x}" {
		t.Errorf("long segment: %q", got)
	}
}

// rt answers a canned response and counts calls.
type rt struct {
	resp *http.Response
	err  error
	n    int
}

func (r *rt) RoundTrip(*http.Request) (*http.Response, error) {
	r.n++
	return r.resp, r.err
}

func fixedRecorder(next http.RoundTripper, path string) *recorder {
	return &recorder{next: next, path: path, session: "sess-1", program: "prwait", now: func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }}
}

func req(t *testing.T, method, rawurl, token string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(method, rawurl, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestRecorderWritesOneSafeLinePerResponse(t *testing.T) {
	const token = "ghp_ThisIsTheSecretToken0123456789"
	path := filepath.Join(t.TempDir(), "state", "ghbudget", "calls.jsonl")
	resp := &http.Response{StatusCode: 200, Header: hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "4999", "X-RateLimit-Used", "1",
		"X-RateLimit-Reset", "1795000000", "X-RateLimit-Resource", "core"), Body: http.NoBody}
	r := fixedRecorder(&rt{resp: resp}, path)
	for i := 0; i < 2; i++ {
		got, err := r.RoundTrip(req(t, "GET", "https://api.github.com/repos/o/r/pulls/7?q=private+search", token))
		if err != nil || got != resp {
			t.Fatalf("the response was not passed through: %v %v", got, err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "q=") {
		t.Fatalf("the ledger leaks: %s", raw)
	}
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Fatalf("%d lines, want 2: %s", n, raw)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm()&0o077 != 0 {
		t.Errorf("directory mode %v is open to others", di.Mode().Perm())
	}
	calls, torn, err := ReadLedger(path, time.Time{}, 0)
	if err != nil || torn != 0 || len(calls) != 2 {
		t.Fatalf("read back: %v %d %v", calls, torn, err)
	}
	c := calls[0]
	if c.Session != "sess-1" || c.Program != "prwait" || c.Method != "GET" || c.Route != "/repos/{o}/{r}/pulls/{n}" || c.Status != 200 ||
		c.Token != Fingerprint(token) || c.Resource != "core" || c.Used != 1 || c.Remaining != 4999 || c.Secondary || c.Source != SourceHeaders {
		t.Errorf("call = %+v", c)
	}
}

func TestRecorderNeverChangesTheResult(t *testing.T) {
	dir := t.TempDir()
	// The ledger path is a directory: every write fails.
	bad := filepath.Join(dir, "calls.jsonl")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	resp := &http.Response{StatusCode: 502, Header: http.Header{}, Body: http.NoBody}
	if got, err := fixedRecorder(&rt{resp: resp}, bad).RoundTrip(req(t, "GET", "https://x/y", "t")); got != resp || err != nil {
		t.Errorf("a failed write changed the result: %v %v", got, err)
	}
	// A transport error is returned as is and recorded nowhere.
	boom := errors.New("boom")
	path := filepath.Join(dir, "ok.jsonl")
	if got, err := fixedRecorder(&rt{err: boom}, path).RoundTrip(req(t, "GET", "https://x/y", "")); got != nil || err != boom {
		t.Errorf("got %v %v", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a call with no response was recorded")
	}
	// An empty path records nothing.
	if _, err := fixedRecorder(&rt{resp: resp}, "").RoundTrip(req(t, "GET", "https://x/y", "")); err != nil {
		t.Error(err)
	}
	// A symlink at the ledger path is refused, its target untouched.
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here")
	}
	if _, err := fixedRecorder(&rt{resp: resp}, link).RoundTrip(req(t, "GET", "https://x/y", "")); err != nil {
		t.Error(err)
	}
	if b, _ := os.ReadFile(target); len(b) != 0 {
		t.Errorf("wrote through a symlink: %s", b)
	}
}

func TestRecorderConstructor(t *testing.T) {
	t.Setenv(SessionEnv, "abc")
	r, ok := Recorder(nil, "p").(*recorder)
	if !ok || r.session != "abc" || r.program == "" || r.next != http.DefaultTransport || r.path != "p" {
		t.Errorf("%+v", r)
	}
}

func TestSecondaryLimitIsFlagged(t *testing.T) {
	for _, c := range []struct {
		status int
		h      http.Header
		want   bool
	}{
		{403, hdr("Retry-After", "60"), true},
		{429, hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "4000", "X-RateLimit-Reset", "1795000000"), true},
		{429, hdr("Retry-After", "60"), true},
		// the primary limit: remaining 0, no retry-after
		{403, hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1795000000"), false},
		{429, hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1795000000"), false},
		// a plain permission 403
		{403, hdr("X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "4000", "X-RateLimit-Reset", "1795000000"), false},
		{200, hdr("Retry-After", "60"), false},
	} {
		path := filepath.Join(t.TempDir(), "c.jsonl")
		resp := &http.Response{StatusCode: c.status, Header: c.h, Body: http.NoBody}
		if _, err := fixedRecorder(&rt{resp: resp}, path).RoundTrip(req(t, "GET", "https://x/y", "t")); err != nil {
			t.Fatal(err)
		}
		calls, _, _ := ReadLedger(path, time.Time{}, 0)
		if len(calls) != 1 || calls[0].Secondary != c.want {
			t.Errorf("%d %v: %+v, want secondary=%v", c.status, c.h, calls, c.want)
		}
	}
}

func TestLedgerRotatesAndStaysBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	pad := strings.Repeat("a", 200)
	for i := 0; i < 8000; i++ {
		c := Call{At: time.Date(2026, 11, 29, 10, 0, i%60, 0, time.UTC), Method: "GET", Route: "/" + pad[:150], Status: 200}
		if err := appendCall(path, c); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{path, path + ".1"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if fi.Size() > ledgerRotateAt+maxLine {
			t.Errorf("%s holds %d bytes", p, fi.Size())
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, fi.Mode().Perm())
		}
	}
	// ReadLedger honours its byte bound and reads the rotated file too.
	calls, torn, err := ReadLedger(path, time.Time{}, 100<<10)
	if err != nil || torn != 0 {
		t.Fatalf("%d torn, %v", torn, err)
	}
	if n := len(calls); n < 300 || n > 700 {
		t.Errorf("a 100 KiB read returned %d calls", n)
	}
	all, _, _ := ReadLedger(path, time.Time{}, 8<<20)
	if len(all) <= len(calls) || len(all) >= 8000+1 {
		t.Errorf("a larger bound read %d calls vs %d", len(all), len(calls))
	}
}

func TestAnExistingWideLedgerIsNarrowed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := appendCall(path, Call{At: time.Now(), Method: "GET", Status: 200}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func TestReadLedgerTornLinesAndSince(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	good := func(sec int, tok string) string {
		return fmt.Sprintf(`{"at":"2026-11-29T10:00:%02dZ","method":"GET","route":"/r","status":200,"token":%q}`, sec, tok)
	}
	content := strings.Join([]string{
		good(1, "deadbeef"),
		`{"at":"2026-11-29T10:00:02Z","method":"GET","route":"/r","sta`, // torn mid-line
		good(3, "ghp_notafingerprint"),                                  // a token-shaped value: refused
		`not json`,
		`{"method":"GET"}`, // no time
		`{"at":"2026-11-29T10:00:04Z","status":-5}`,
		strings.Repeat("x", 9000), // over-long
		"",
		good(5, ""),
	}, "\n") + "\n" + `{"at":"2026-11-29T10:00:06Z","method":"GET","rou` // torn last line, no newline
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	calls, torn, err := ReadLedger(path, time.Time{}, 0)
	if err != nil || len(calls) != 2 || torn != 7 {
		t.Fatalf("%d calls, %d torn, %v: %+v", len(calls), torn, err, calls)
	}
	since := time.Date(2026, 11, 29, 10, 0, 3, 0, time.UTC)
	calls, _, _ = ReadLedger(path, since, 0)
	if len(calls) != 1 || calls[0].At.Second() != 5 {
		t.Errorf("since: %+v", calls)
	}
	// a missing ledger is empty, not an error
	if c, torn, err := ReadLedger(filepath.Join(t.TempDir(), "none"), time.Time{}, 0); c != nil || torn != 0 || err != nil {
		t.Errorf("missing: %v %d %v", c, torn, err)
	}
	// a directory is an error, not an empty ledger
	if _, _, err := ReadLedger(t.TempDir(), time.Time{}, 0); err == nil {
		t.Error("a directory read as a ledger")
	}
	// a cut inside the first line drops that partial line without counting it
	big := strings.Repeat(good(1, "")+"\n", 50)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	calls, torn, _ = ReadLedger(path, time.Time{}, int64(len(good(1, ""))*3+10))
	if torn != 0 || len(calls) != 3 {
		t.Errorf("tail cut: %d calls, %d torn", len(calls), torn)
	}
	// a bound inside a single line yields nothing, not garbage
	calls, torn, _ = ReadLedger(path, time.Time{}, 20)
	if len(calls) != 0 || torn != 0 {
		t.Errorf("tiny bound: %d calls, %d torn", len(calls), torn)
	}
}

func call(session, prog string, used int, reset int64, res string) Call {
	return Call{
		At: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC).Add(time.Duration(used) * time.Second), Session: session, Program: prog, Method: "GET", Route: "/r", Status: 200, Token: "deadbeef",
		Reading: Reading{Resource: res, Limit: 5000, Used: used, Remaining: 5000 - used, Reset: time.Unix(reset, 0).UTC(), Source: SourceHeaders},
	}
}

func TestAttributeTwoSessionsAndAGap(t *testing.T) {
	const r = 1795000000
	calls := []Call{
		call("A", "prwait", 100, r, "core"), // 99 spent before the ledger heard anything
		call("B", "ghmerge", 101, r, "core"),
		call("A", "prwait", 102, r, "core"),
		call("", "ghrelease", 110, r, "core"), // 7 units of someone unrecorded in between
		call("B", "ghmerge", 111, r, "core"),
		// out of arrival order: ordering is by the counter, not by position
		call("A", "prwait", 103, r, "core"),
		// another window, another resource: kept apart
		call("A", "prwait", 40, r+3600, "core"),
		call("A", "prwait", 5, r, "search"),
		// no reading: says nothing about the counter
		{At: time.Now(), Session: "Z", Method: "GET", Route: "/x", Status: 200},
	}
	got := Attribute(calls, time.Time{}, time.Time{})
	if len(got) != 3 {
		t.Fatalf("%d attributions: %+v", len(got), got)
	}
	var core Attribution
	for _, a := range got {
		if a.Resource == "core" && a.Reset.Unix() == r {
			core = a
		}
	}
	// counter 100,101,102,103,110,111 -> A:100(1) B:101(1) A:102(1) A:103(1) ghrelease:110(1, gap 6) B:111(1)
	if core.Consumed != 111 || core.Attributed != 6 || core.Unattributed != 105 {
		t.Fatalf("core: %+v", core)
	}
	wantBy := []Spend{
		{Session: "A", Program: "prwait", Calls: 3, Units: 3},
		{Session: "B", Program: "ghmerge", Calls: 2, Units: 2},
		{Session: "", Program: "ghrelease", Calls: 1, Units: 1},
	}
	if !reflect.DeepEqual(core.By, wantBy) {
		t.Errorf("by: %+v\nwant %+v", core.By, wantBy)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Reset.Before(got[i-1].Reset) {
			t.Errorf("not ordered by window: %+v", got)
		}
	}
	for _, a := range got {
		if a.Attributed+a.Unattributed != a.Consumed || a.Unattributed < 0 {
			t.Errorf("%+v does not add up", a)
		}
	}
}

func TestAttributeGraphqlChargesTheWholeStepAndZeroStepsCostNothing(t *testing.T) {
	const r = 1795000000
	calls := []Call{
		call("A", "p", 10, r, "graphql"),
		call("A", "p", 14, r, "graphql"),
		call("B", "q", 14, r, "graphql"), // a cached answer: the counter did not move
		call("B", "q", 15, r, "graphql"),
	}
	got := Attribute(calls, time.Time{}, time.Time{})
	if len(got) != 1 || got[0].Consumed != 15 || got[0].Attributed != 5 || got[0].Unattributed != 10 {
		t.Fatalf("%+v", got)
	}
	core := []Call{call("A", "p", 7, r, "core"), call("A", "p", 7, r, "core"), call("B", "q", 7, r, "core")}
	g := Attribute(core, time.Time{}, time.Time{})
	if g[0].Attributed != 1 {
		t.Errorf("repeated counter: %+v", g[0])
	}
}

func TestAttributeWindowBounds(t *testing.T) {
	const r = 1795000000
	a, b := call("A", "p", 1, r, "core"), call("A", "p", 2, r, "core")
	b.At = a.At.Add(time.Hour)
	if got := Attribute([]Call{a, b}, a.At.Add(time.Minute), time.Time{}); len(got) != 1 || got[0].Consumed != 2 || got[0].By[0].Calls != 1 {
		t.Errorf("since: %+v", got)
	}
	if got := Attribute([]Call{a, b}, time.Time{}, b.At); len(got) != 1 || got[0].Consumed != 1 {
		t.Errorf("until is exclusive: %+v", got)
	}
	if got := Attribute(nil, time.Time{}, time.Time{}); got != nil {
		t.Errorf("empty ledger: %+v", got)
	}
}

func TestNewest(t *testing.T) {
	const r = 1795000000
	a, b := call("A", "p", 1, r, "core"), call("A", "p", 2, r, "core")
	a.ObservedAt = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	b.ObservedAt = a.ObservedAt.Add(time.Minute)
	other := call("A", "p", 9, r, "core")
	other.Token = "cafebabe"
	other.ObservedAt = b.ObservedAt.Add(time.Hour)
	got, ok := Newest([]Call{b, a, other}, "deadbeef", "core")
	if !ok || got.Used != 2 {
		t.Errorf("%+v %v", got, ok)
	}
	if _, ok := Newest([]Call{a}, "deadbeef", "graphql"); ok {
		t.Error("a reading of another resource")
	}
	if _, ok := Newest([]Call{{Token: "deadbeef"}}, "deadbeef", ""); ok {
		t.Error("a call with no reading counted as one")
	}
}

func TestDefaultLedgerPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	if got := DefaultLedgerPath(); got != filepath.Join("/state", "ghbudget", "calls.jsonl") {
		t.Errorf("%q", got)
	}
	t.Setenv("XDG_STATE_HOME", "relative/dir")
	t.Setenv("HOME", "/home/x")
	if got := DefaultLedgerPath(); !strings.HasSuffix(got, filepath.Join(".local", "state", "ghbudget", "calls.jsonl")) || strings.Contains(got, "relative") {
		t.Errorf("%q", got)
	}
}
