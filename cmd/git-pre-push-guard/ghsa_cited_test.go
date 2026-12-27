package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// citedFake answers the pushed repository (o/r) as public with no advisory of
// its own, the global database and the org listing with 404, and any other
// /repos/{owner}/{repo}/security-advisories/{id} with what answer says.
type citedFake struct {
	answer func(path string) (int, http.Header, []byte, error)
	paths  []string // cross-repository requests only
	global int
	org    int
}

func (f *citedFake) get(path string) (int, http.Header, []byte, error) {
	switch {
	case path == "/repos/o/r":
		return 200, nil, []byte(`{"private":false}`), nil
	case strings.HasPrefix(path, "/repos/o/r/security-advisories/"):
		return 404, nil, nil, nil
	case strings.HasPrefix(path, "/advisories/"):
		f.global++
		return 404, nil, nil, nil
	case strings.HasPrefix(path, "/orgs/"):
		f.org++
		return 404, nil, nil, nil
	}
	f.paths = append(f.paths, path)
	st, h, b, err := f.answer(path)
	// %ID% in a body is the id asked for, as GitHub's answer names it
	_, id, _ := strings.Cut(path, "/security-advisories/")
	return st, h, bytes.ReplaceAll(b, []byte("%ID%"), []byte(id)), err
}

func withCited(t *testing.T, f *citedFake) {
	t.Helper()
	old := ghsaAPI
	ghsaAPI = f.get
	t.Cleanup(func() { ghsaAPI = old })
}

func advisoryBody(state, publishedAt string) []byte {
	if publishedAt == "" {
		return []byte(fmt.Sprintf(`{"ghsa_id":"%%ID%%","state":%q,"published_at":null}`, state))
	}
	return []byte(fmt.Sprintf(`{"ghsa_id":"%%ID%%","state":%q,"published_at":%q}`, state, publishedAt))
}

// A cited repository's answer is evidence only when it names the id asked for.
func TestCitedAnswerOfAnotherIDIsRefused(t *testing.T) {
	id := synthID("mpqr")
	for name, body := range map[string]string{
		"another id": `{"ghsa_id":"` + synthID("vwxc") + `","state":"published","published_at":"2026-01-02T03:04:05Z"}`,
		"no id":      `{"state":"published","published_at":"2026-01-02T03:04:05Z"}`,
		"empty id":   `{"ghsa_id":"","state":"published","published_at":"2026-01-02T03:04:05Z"}`,
	} {
		withCited(t, &citedFake{answer: func(string) (int, http.Header, []byte, error) {
			return 200, nil, []byte(body), nil
		}})
		code, out := push(t, urlFor("go-filesystems", "nfs", id))
		if code != 1 || !strings.Contains(out, "go-filesystems/nfs") || !strings.Contains(out, "; unread") {
			t.Fatalf("%s: code %d: %s", name, code, out)
		}
	}
}

func TestCitedIDMatchIsCaseInsensitive(t *testing.T) {
	id := synthID("mpqr")
	withCited(t, &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, []byte(`{"ghsa_id":"` + strings.ToUpper(id) + `","state":"published","published_at":"2026-01-02T03:04:05Z"}`), nil
	}})
	if code, out := push(t, urlFor("go-filesystems", "nfs", strings.ToLower(id))); code != 0 {
		t.Fatalf("refused: %s", out)
	}
}

// An owner (or repository) name shaped like an id is an id: it is not printed.
func TestAnOwnerShapedLikeAnIDIsNotPrinted(t *testing.T) {
	id := synthID("mpqr")
	owner := synthID("vwxc")
	for name, url := range map[string]string{
		"owner": urlFor(owner, "nfs", id),
		"repo":  urlFor("go-filesystems", owner, id),
	} {
		withCited(t, &citedFake{answer: status(404)})
		code, out := push(t, url)
		if code != 1 {
			t.Fatalf("%s: passed", name)
		}
		if strings.Contains(strings.ToLower(out), strings.ToLower(owner)) || strings.Contains(strings.ToLower(out), "vwxc") {
			t.Fatalf("%s: the id-shaped name was printed: %s", name, out)
		}
	}
	// the invalid-name message too
	withCited(t, &citedFake{answer: status(404)})
	code, out := push(t, urlFor(owner+"_", "nfs", id))
	if code != 1 || strings.Contains(strings.ToLower(out), "vwxc") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func status(code int) func(string) (int, http.Header, []byte, error) {
	return func(string) (int, http.Header, []byte, error) { return code, nil, nil, nil }
}

func urlFor(owner, repo, id string) string {
	return "https://github.com/" + owner + "/" + repo + "/security/advisories/" + id
}

// push judges a one-commit push of msg to the public repository o/r.
func push(t *testing.T, msg string) (int, string) {
	t.Helper()
	refs := pushOne(t, msg, "x")
	var errb bytes.Buffer
	code := judgeGHSA([]string{"origin", pubURL}, refs, &errb)
	return code, errb.String()
}

func TestCitedURLPublishedInAnotherOrgPasses(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, advisoryBody("published", "2026-01-02T03:04:05Z"), nil
	}}
	withCited(t, f)
	code, out := push(t, "see "+urlFor("go-filesystems", "nfs", id))
	if code != 0 {
		t.Fatalf("a published advisory of another organisation, cited by URL, was refused: %s", out)
	}
	if want := "/repos/go-filesystems/nfs/security-advisories/GHSA-" + strings.ToLower(id[5:]); len(f.paths) != 1 || f.paths[0] != want {
		t.Fatalf("paths %v, want [%s]", f.paths, want)
	}
	if f.org != 0 {
		t.Fatalf("the org listing was read though the URL answered: %d", f.org)
	}
}

func TestCitedURLWithdrawnAfterPublicationPasses(t *testing.T) {
	id := synthID("mpqr")
	withCited(t, &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, advisoryBody("withdrawn", "2025-01-02T03:04:05Z"), nil
	}})
	if code, out := push(t, urlFor("a", "b", id)); code != 0 {
		t.Fatalf("withdrawn after publication refused: %s", out)
	}
}

func TestCitedURLNotPublishedIsRefusedWithItsOwnMessage(t *testing.T) {
	id := synthID("mpqr")
	for _, st := range []string{"draft", "triage", "closed", "withdrawn"} {
		withCited(t, &citedFake{answer: func(string) (int, http.Header, []byte, error) {
			return 200, nil, advisoryBody(st, ""), nil
		}})
		code, out := push(t, urlFor("go-filesystems", "nfs", id))
		if code != 1 {
			t.Fatalf("state %s passed", st)
		}
		if !strings.Contains(out, "go-filesystems/nfs") || !strings.Contains(out, "NOT PUBLISHED (state "+st+")") || strings.Contains(out, "; unread") {
			t.Fatalf("state %s: message %q", st, out)
		}
		if strings.Contains(strings.ToLower(out), strings.ToLower(id)) {
			t.Fatalf("the refusal prints the id: %s", out)
		}
	}
	// state "published" without published_at is not positive evidence
	withCited(t, &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, advisoryBody("published", ""), nil
	}})
	if code, _ := push(t, urlFor("a", "b", id)); code != 1 {
		t.Fatal("a null published_at passed")
	}
}

// An unread answer is never "not published": each has its own message naming
// owner/repo and the HTTP code or condition.
func TestCitedURLUnreadAnswersEachHaveTheirOwnRefusal(t *testing.T) {
	id := synthID("mpqr")
	rate := http.Header{}
	rate.Set("X-RateLimit-Remaining", "0")
	cases := []struct {
		name   string
		answer func(string) (int, http.Header, []byte, error)
		want   string
	}{
		{"404", status(404), "HTTP 404"},
		{"401", status(401), "HTTP 401, not authorised"},
		{"403", status(403), "HTTP 403, not authorised"},
		{"403 rate", func(string) (int, http.Header, []byte, error) { return 403, rate, nil, nil }, "HTTP 403, rate limit"},
		{"429", status(429), "HTTP 429, rate limit"},
		{"500", status(500), "HTTP 500;"},
		{"timeout", func(string) (int, http.Header, []byte, error) { return 0, nil, nil, errors.New(errTextTimeout) }, "timed out"},
		{"cap", func(string) (int, http.Header, []byte, error) { return 0, nil, nil, errors.New(errTextTooLarge) }, "8 MiB cap"},
		{"transport", func(string) (int, http.Header, []byte, error) { return 0, nil, nil, errors.New("boom") }, "request failed"},
		{"garbled", func(string) (int, http.Header, []byte, error) { return 200, nil, []byte("{"), nil }, "not readable JSON"},
	}
	for _, c := range cases {
		withCited(t, &citedFake{answer: c.answer})
		code, out := push(t, urlFor("go-filesystems", "nfs", id))
		if code != 1 {
			t.Fatalf("%s: passed", c.name)
		}
		if !strings.Contains(out, "github.com/go-filesystems/nfs") || !strings.Contains(out, c.want) || !strings.Contains(out, "unread") {
			t.Fatalf("%s: message lacks %q: %s", c.name, c.want, out)
		}
		if strings.Contains(out, "NOT PUBLISHED") {
			t.Fatalf("%s: an unread answer was reported as not published: %s", c.name, out)
		}
	}
}

func TestCitedURLDeadlineHasItsOwnMessage(t *testing.T) {
	id := synthID("mpqr")
	now := time.Unix(1_000_000, 0)
	oldClock := ghsaClock
	ghsaClock = func() time.Time { return now }
	t.Cleanup(func() { ghsaClock = oldClock })
	f := &citedFake{}
	f.answer = func(string) (int, http.Header, []byte, error) {
		t.Fatal("a request after the deadline")
		return 0, nil, nil, nil
	}
	old := ghsaAPI
	// the deadline passes right after the global 404: the cross-repo request is
	// never sent
	ghsaAPI = func(p string) (int, http.Header, []byte, error) {
		if strings.HasPrefix(p, "/advisories/") {
			now = now.Add(ghsaTotal + time.Second)
		}
		return f.get(p)
	}
	t.Cleanup(func() { ghsaAPI = old })
	code, out := push(t, urlFor("a", "b", id))
	if code != 1 || !strings.Contains(out, "deadline") || !strings.Contains(out, "github.com/a/b") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestCitedURLMalformedOwnerRepoMakesNoRequest(t *testing.T) {
	id := synthID("mpqr")
	for _, u := range []string{
		urlFor("a_b", "r", id),                   // underscore is not a login character
		urlFor("-a", "r", id),                    // leading hyphen
		urlFor("a-", "r", id),                    // trailing hyphen
		urlFor("a", "..", id),                    // dot segment
		urlFor("a", ".", id),                     // dot segment
		urlFor(strings.Repeat("a", 40), "r", id), // 40 > 39
		urlFor("a", strings.Repeat("r", 101), id),
	} {
		f := &citedFake{answer: func(string) (int, http.Header, []byte, error) {
			return 200, nil, advisoryBody("published", "2026-01-02T03:04:05Z"), nil
		}}
		withCited(t, f)
		code, out := push(t, u)
		if code != 1 || len(f.paths) != 0 {
			t.Fatalf("%s: code %d, requests %v", u, code, f.paths)
		}
		if !strings.Contains(out, "not a valid GitHub owner/repo name") {
			t.Fatalf("%s: %s", u, out)
		}
	}
}

// A bare id, or a URL on another host or without the advisory path, keeps the
// older behaviour: no cross-repository request.
func TestBareIDAndForeignURLsAreUnchanged(t *testing.T) {
	id := synthID("mpqr")
	for _, msg := range []string{
		"fix " + id,
		"see https://example.org/a/b/security/advisories/" + id,
		"see https://github.com/a/b/issues/" + id,
		"see http://github.com/a/b/security/advisories/" + id,
	} {
		f := &citedFake{answer: func(string) (int, http.Header, []byte, error) {
			return 200, nil, advisoryBody("published", "2026-01-02T03:04:05Z"), nil
		}}
		withCited(t, f)
		if code, _ := push(t, msg); code != 1 || len(f.paths) != 0 {
			t.Fatalf("%q: code %d, cross-repo requests %v", msg, code, f.paths)
		}
	}
}

// The URL only says where to ask: a global-database hit does not need it, and
// the pushed repository itself is not asked twice.
func TestCitedURLOfThePushedRepoIsNotAskedAgain(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: status(500)}
	withCited(t, f)
	if code, _ := push(t, urlFor("o", "r", id)); code != 1 || len(f.paths) != 0 {
		t.Fatalf("code %d, paths %v", code, f.paths)
	}
}

func TestCitedURLsShareTheBoundAndStayInsideIt(t *testing.T) {
	var ids []string
	var msg strings.Builder
	chars := []string{"2", "3", "4", "5", "6", "7", "8", "9", "c", "f", "g", "h", "j", "m", "p"}
	for i := 0; i < 15; i++ {
		id := synthID(strings.Repeat(chars[i], 4))
		ids = append(ids, id)
		msg.WriteString(urlFor("x", fmt.Sprintf("r%d", i), id) + "\n")
	}
	f := &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, advisoryBody("published", "2026-01-02T03:04:05Z"), nil
	}}
	withCited(t, f)
	code, out := push(t, msg.String())
	if code != 1 {
		t.Fatalf("15 cited advisories passed within a bound of %d", orgAdvisoryPages)
	}
	if len(f.paths) != orgAdvisoryPages {
		t.Fatalf("%d cross-repo requests, want exactly the bound %d", len(f.paths), orgAdvisoryPages)
	}
	if !strings.Contains(out, "bound of 10 requests per push") || f.org != 0 {
		t.Fatalf("org listing %d, message: %s", f.org, out)
	}
}

// Lookups and the org listing draw on ONE bound.
func TestCitedLookupsSpendTheOrgListingBound(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: status(404)}
	withCited(t, f)
	sib := &siblingCache{owner: "o", pages: orgAdvisoryPages}
	sib.cite(id, "a/b")
	if advisoryPublished("o", "r", id, sib) || len(f.paths) != 0 || f.org != 0 {
		t.Fatalf("requests made past the bound: %v, org %d", f.paths, f.org)
	}
}

// A global 403 stays unread: the cross-repo lookup follows only a clean 404.
func TestCitedURLIsNotAskedAfterANon404Global(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: func(string) (int, http.Header, []byte, error) {
		return 200, nil, advisoryBody("published", "2026-01-02T03:04:05Z"), nil
	}}
	old := ghsaAPI
	ghsaAPI = func(p string) (int, http.Header, []byte, error) {
		if strings.HasPrefix(p, "/advisories/") {
			return 403, nil, nil, nil
		}
		return f.get(p)
	}
	t.Cleanup(func() { ghsaAPI = old })
	sib := &siblingCache{owner: "o"}
	sib.cite(id, "a/b")
	if advisoryPublished("o", "r", id, sib) || len(f.paths) != 0 {
		t.Fatalf("asked after a global 403: %v", f.paths)
	}
}

func TestGHSAURLReadsOnlyTheIDItCovers(t *testing.T) {
	a, b := synthID("mpqr"), synthID("cfgh")
	_, ids, repos := ghsaIn("see " + urlFor("o1", "r1", a) + " and bare " + b + " and " + strings.ToUpper(urlFor("O2", "R2", b)))
	if len(ids) != 3 || repos[0] != "o1/r1" || repos[1] != "" || repos[2] != "O2/R2" {
		t.Fatalf("ids %v repos %v", ids, repos)
	}
}

func TestValidOwnerRepo(t *testing.T) {
	for _, c := range []struct {
		o, r string
		ok   bool
	}{
		{"go-filesystems", "nfs", true},
		{"a", "r.x_y-z", true},
		{strings.Repeat("a", 39), strings.Repeat("r", 100), true},
		{"a--b", "r", true},
		{"", "r", false},
		{"a", "", false},
		{"a/b", "r", false},
		{"a", "r/s", false},
		{"a b", "r", false},
		{"a", "..", false},
		{"%2e", "r", false},
	} {
		if validOwnerRepo(c.o, c.r) != c.ok {
			t.Errorf("%q/%q: want %v", c.o, c.r, c.ok)
		}
	}
}

// The refusal tells the ways a request ends apart by the error text; the real
// transport and ghsaCall must keep spelling them so.
func TestRealAPIErrorTexts(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = w.Write(bytes.Repeat([]byte(" "), ghsaMaxBody+1))
			return
		}
		<-release
	}))
	defer srv.Close()
	defer close(release)
	tok := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tok, []byte("sekret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldBase, oldTok, oldDL := ghsaBase, ghsaTokenPath, ghsaDeadline
	t.Cleanup(func() { ghsaBase, ghsaTokenPath, ghsaDeadline = oldBase, oldTok, oldDL })
	ghsaBase, ghsaTokenPath = srv.URL, func() string { return tok }

	if _, _, _, err := realGHSAAPI("/big"); err == nil || err.Error() != errTextTooLarge {
		t.Fatalf("cap: %v", err)
	}
	ghsaDeadline = time.Now().Add(100 * time.Millisecond)
	if _, _, _, err := realGHSAAPI("/hang"); err == nil || err.Error() != errTextTimeout {
		t.Fatalf("timeout: %v", err)
	}
	ghsaDeadline = time.Now().Add(-time.Second)
	if _, _, _, err := ghsaCall("/x"); err == nil || err.Error() != errTextDeadline {
		t.Fatalf("deadline: %v", err)
	}
}

func TestBareIDRefusalCitesNoURL(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: status(404)}
	withCited(t, f)
	code, out := push(t, "fixes "+id)
	if code != 1 || len(f.paths) != 0 {
		t.Fatalf("bare id: code %d, requests %v", code, f.paths)
	}
	if strings.Contains(out, "cited advisory URL") {
		t.Fatalf("a bare id earned a cited-URL line: %s", out)
	}
}

func TestSameRepoCitedTwiceIsAskedOnce(t *testing.T) {
	id := synthID("mpqr")
	f := &citedFake{answer: status(404)}
	withCited(t, f)
	code, out := push(t, urlFor("Go-Filesystems", "nfs", id)+" and "+urlFor("go-filesystems", "NFS", id))
	if code != 1 || len(f.paths) != 1 {
		t.Fatalf("code %d, requests %v", code, f.paths)
	}
	if n := strings.Count(out, "cited advisory URL"); n != 1 {
		t.Fatalf("%d cited lines, want 1: %s", n, out)
	}
}

// TestPublishedAtSetReadsOnlyADateTime asserts both sides of each refusal in
// publishedAtSet: an absent field (nil) and any text that is not an RFC 3339
// date-time are no evidence; a date-time is.
func TestPublishedAtSetReadsOnlyADateTime(t *testing.T) {
	s := func(v string) *string { return &v }
	for _, c := range []struct {
		name string
		p    *string
		want bool
	}{
		{"absent", nil, false},
		{"empty", s(""), false},
		{"blank", s("  "), false},
		{"not a date", s("yes"), false},
		{"date only", s("2024-01-02"), false},
		{"date-time", s("2024-01-02T03:04:05Z"), true},
		{"date-time with offset", s("2024-01-02T03:04:05+01:00"), true},
	} {
		got, panicked := publishedAtSetNoPanic(c.p)
		if panicked != nil {
			t.Errorf("%s: publishedAtSet panicked (%v), want %v", c.name, panicked, c.want)
			continue
		}
		if got != c.want {
			t.Errorf("%s: publishedAtSet = %v, want %v", c.name, got, c.want)
		}
	}
}

// publishedAtSetNoPanic turns a crash of publishedAtSet into a value, so an
// absent field that is dereferenced fails an assertion, not the whole suite.
func publishedAtSetNoPanic(p *string) (got bool, panicked any) {
	defer func() { panicked = recover() }()
	return publishedAtSet(p), nil
}
