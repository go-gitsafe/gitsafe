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

// orgFake answers the repository and global lookups with 404 and the org
// listing the way api.github.com does: CURSOR-paginated. It IGNORES any `page`
// parameter (measured 2026-12-10: per_page=1&page=1 and &page=2 return the same
// entry) and serves pages[n] for the cursor `after=cN`, with a Link rel="next"
// to the following one. nextBase replaces the host of that link.
type orgFake struct {
	pages     []string
	nextBase  string // default ghsaBase
	orgStatus int
	orgErr    error
	orgCalls  int
	paths     []string
	onOrg     func() // runs at each org request
}

func (o *orgFake) get(path string) (int, http.Header, []byte, error) {
	switch {
	case strings.HasPrefix(path, "/orgs/"):
		o.orgCalls++
		o.paths = append(o.paths, path)
		if o.onOrg != nil {
			o.onOrg()
		}
		if o.orgErr != nil {
			return 0, nil, nil, o.orgErr
		}
		if o.orgStatus != 0 {
			// a well-formed list naming the id as published: only the status
			// can make the answer unread
			return o.orgStatus, nil, []byte("[" + entry(synthID("mpqr"), "published") + "]"), nil
		}
		n := 0
		if _, c, ok := strings.Cut(path, "after=c"); ok {
			fmt.Sscanf(c, "%d", &n)
		}
		if n >= len(o.pages) {
			return 200, nil, []byte(`[]`), nil
		}
		h := http.Header{}
		if n+1 < len(o.pages) {
			base := o.nextBase
			if base == "" {
				base = ghsaBase
			}
			h.Add("Link", fmt.Sprintf(`<%s/orgs/o/security-advisories?state=published&per_page=100&after=c%d>; rel="next"`, base, n+1))
		}
		return 200, h, []byte(o.pages[n]), nil
	case strings.Contains(path, "/security-advisories/"), strings.HasPrefix(path, "/advisories/"):
		return 404, nil, nil, nil
	}
	return 200, nil, []byte(`{"private":false}`), nil
}

func withOrg(t *testing.T, o *orgFake) {
	t.Helper()
	old := ghsaAPI
	ghsaAPI = o.get
	t.Cleanup(func() { ghsaAPI = old })
}

// entry is a listing item; a published one carries its published_at, as GitHub's
// answers do.
func entry(id, state string) string {
	if state == "published" {
		return fmt.Sprintf(`{"ghsa_id":%q,"state":%q,"published_at":"2026-01-02T03:04:05Z"}`, id, state)
	}
	return fmt.Sprintf(`{"ghsa_id":%q,"state":%q}`, id, state)
}

// A listing item that says "published" but has no published_at is not evidence.
func TestSiblingPublishedWithoutPublishedAtIsRefused(t *testing.T) {
	id := synthID("mpqr")
	for _, e := range []string{
		fmt.Sprintf(`{"ghsa_id":%q,"state":"published"}`, id),
		fmt.Sprintf(`{"ghsa_id":%q,"state":"published","published_at":null}`, id),
		fmt.Sprintf(`{"ghsa_id":%q,"state":"published","published_at":""}`, id),
	} {
		withOrg(t, &orgFake{pages: []string{list(e)}})
		if published(nil, id) {
			t.Fatalf("passed without a published_at: %s", e)
		}
	}
}

func list(es ...string) string { return "[" + strings.Join(es, ",") + "]" }

func published(o *orgFake, id string) bool { return advisoryPublished("o", "r", id, nil) }

func TestSiblingPublishedAdvisoryPasses(t *testing.T) {
	id := synthID("mpqr")
	o := &orgFake{pages: []string{list(entry(synthID("vwxc"), "published"), entry(strings.ToLower(id), "published"))}}
	withOrg(t, o)
	if !published(o, id) {
		t.Fatal("a sibling's published advisory must pass")
	}
	if o.orgCalls != 1 || !strings.Contains(o.paths[0], "/orgs/o/security-advisories") {
		t.Fatalf("paths %v", o.paths)
	}
	if strings.Contains(o.paths[0], "page=") && !strings.Contains(o.paths[0], "per_page=") {
		t.Fatalf("the endpoint has no page parameter: %v", o.paths)
	}
}

func TestSiblingDraftOrTriageIsRefused(t *testing.T) {
	id := synthID("mpqr")
	for _, st := range []string{"draft", "triage", "closed"} {
		withOrg(t, &orgFake{pages: []string{list(entry(id, st))}})
		if published(nil, id) {
			t.Fatalf("state %s passed", st)
		}
	}
}

// A withdrawn advisory was published: its id is public (it stays in the global
// database), so it passes; one withdrawn before publication has no
// published_at and is refused.
func TestWithdrawnIsExplicit(t *testing.T) {
	id := synthID("mpqr")
	wasPublished := fmt.Sprintf(`{"ghsa_id":%q,"state":"withdrawn","published_at":"2024-01-02T03:04:05Z","withdrawn_at":"2024-02-02T03:04:05Z"}`, id)
	neverPublished := fmt.Sprintf(`{"ghsa_id":%q,"state":"withdrawn","published_at":null,"withdrawn_at":"2024-02-02T03:04:05Z"}`, id)
	withOrg(t, &orgFake{pages: []string{list(wasPublished)}})
	if !published(nil, id) {
		t.Fatal("a withdrawn advisory that had been published is public")
	}
	withOrg(t, &orgFake{pages: []string{list(neverPublished)}})
	if published(nil, id) {
		t.Fatal("an advisory withdrawn before publication passed")
	}
}

func TestOrgListingUnreadIsRefused(t *testing.T) {
	id := synthID("mpqr")
	for name, o := range map[string]*orgFake{
		"403":     {orgStatus: http.StatusForbidden},
		"401":     {orgStatus: http.StatusUnauthorized},
		"429":     {orgStatus: http.StatusTooManyRequests},
		"404":     {orgStatus: http.StatusNotFound},
		"timeout": {orgErr: errors.New("request failed")},
		"garbled": {pages: []string{`{"not":"a list"}`}},
	} {
		withOrg(t, o)
		if published(o, id) {
			t.Fatalf("%s: passed", name)
		}
	}
}

func fullPage(first string) string {
	es := make([]string, 0, orgAdvisoryPage)
	es = append(es, entry(first, "published"))
	for len(es) < orgAdvisoryPage {
		es = append(es, entry(synthID("vwxc"), "published"))
	}
	return list(es...)
}

// The id sits on the third cursor page: it is found by following Link, with no
// `page` parameter ever sent, and the pages after it are not read.
func TestIDOnThirdCursorPageIsFound(t *testing.T) {
	id := synthID("mpqr")
	o := &orgFake{pages: []string{fullPage(synthID("vwxc")), fullPage(synthID("vwxc")), fullPage(id), fullPage(synthID("vwxc"))}}
	withOrg(t, o)
	if !published(o, id) {
		t.Fatal("an id on page 3 was not found")
	}
	if o.orgCalls != 3 {
		t.Fatalf("%d org calls, want 3", o.orgCalls)
	}
	for _, p := range o.paths {
		if strings.Contains(p, "&page=") || strings.Contains(p, "?page=") {
			t.Fatalf("a page parameter was sent: %s", p)
		}
	}
}

// Ten requests are read; an id behind the tenth is UNREAD and refused, an id on
// the tenth is still found.
func TestCursorBoundIsFailClosed(t *testing.T) {
	id := synthID("mpqr")
	pages := make([]string, orgAdvisoryPages+2)
	for i := range pages {
		pages[i] = fullPage(synthID("vwxc"))
	}
	pages[orgAdvisoryPages] = fullPage(id) // the 11th
	o := &orgFake{pages: pages}
	withOrg(t, o)
	if published(o, id) {
		t.Fatal("an id past the bound passed")
	}
	if o.orgCalls != orgAdvisoryPages {
		t.Fatalf("%d org calls, want %d", o.orgCalls, orgAdvisoryPages)
	}
	pages[orgAdvisoryPages-1] = fullPage(id)
	o.orgCalls = 0
	if !published(o, id) {
		t.Fatal("an id on the last allowed page was missed")
	}
}

func TestAListingWithoutNextEndsTheSearch(t *testing.T) {
	o := &orgFake{pages: []string{list(entry(synthID("vwxc"), "published"))}}
	withOrg(t, o)
	if published(o, synthID("mpqr")) || o.orgCalls != 1 {
		t.Fatalf("org calls %d, want 1", o.orgCalls)
	}
}

// A next link to another host is not followed: nothing, the token least of all,
// is sent there. The id behind it stays unread, so it is refused.
func TestForeignNextLinkIsNotFollowed(t *testing.T) {
	id := synthID("mpqr")
	for _, base := range []string{"https://evil.example", "http://api.github.com", "https://api.github.com.evil.example", "https://user@evil.example"} {
		o := &orgFake{nextBase: base, pages: []string{fullPage(synthID("vwxc")), fullPage(id)}}
		withOrg(t, o)
		if published(o, id) {
			t.Fatalf("%s: passed through a foreign next link", base)
		}
		if o.orgCalls != 1 {
			t.Fatalf("%s: %d org calls, want 1", base, o.orgCalls)
		}
	}
}

func TestNextPath(t *testing.T) {
	h := func(v ...string) http.Header { return http.Header{"Link": v} }
	api := ghsaBase + "/orgs/o/security-advisories?per_page=100&after=abc"
	for name, tc := range map[string]struct {
		h    http.Header
		want string
		ok   bool
	}{
		"none":        {h(), "", true},
		"prev only":   {h(`<` + api + `>; rel="prev"`), "", true},
		"next":        {h(`<` + api + `>; rel="next"`), "/orgs/o/security-advisories?per_page=100&after=abc", true},
		"prev, next":  {h(`<` + api + `>; rel="prev", <` + api + `>; rel="next"`), "/orgs/o/security-advisories?per_page=100&after=abc", true},
		"two headers": {h(`<`+api+`>; rel="prev"`, `<`+api+`>; rel="next"`), "/orgs/o/security-advisories?per_page=100&after=abc", true},
		"foreign":     {h(`<https://evil.example/x>; rel="next"`), "", false},
		"relative":    {h(`</x>; rel="next"`), "", false},
		"garbage":     {h(`rel="next"`), "", true},
	} {
		got, ok := nextPath(tc.h)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %q %v, want %q %v", name, got, ok, tc.want, tc.ok)
		}
	}
}

// The listing is read once for N ids: found ids and unfound ids share it.
func TestListingIsFetchedOncePerPush(t *testing.T) {
	ids := []string{synthID("mpqr"), synthID("cfgh"), synthID("jmpq"), synthID("rvwx")}
	o := &orgFake{pages: []string{list(entry(ids[0], "published"), entry(ids[1], "published"), entry(ids[2], "published"))}}
	withOrg(t, o)
	sib := &siblingCache{owner: "o"}
	for _, id := range ids {
		want := id != ids[3]
		if advisoryPublished("o", "r", id, sib) != want {
			t.Fatalf("%s: want %v", id, want)
		}
	}
	if o.orgCalls != 1 {
		t.Fatalf("%d org calls for %d ids, want 1", o.orgCalls, len(ids))
	}
}

// Through judgeGHSA: one commit naming two ids costs one listing, and the
// deadline of the push is set.
func TestJudgeReadsTheListingOnce(t *testing.T) {
	a, b := synthID("mpqr"), synthID("cfgh")
	refs := pushOne(t, "fix "+a+" and "+b, "x")
	o := &orgFake{pages: []string{list(entry(a, "published"), entry(b, "published"))}}
	withOrg(t, o)
	var during time.Time
	o.onOrg = func() { during = ghsaDeadline }
	var errb bytes.Buffer
	if code := judgeGHSA([]string{"origin", pubURL}, refs, &errb); code != 0 || o.orgCalls != 1 {
		t.Fatalf("code %d, %d org calls: %s", code, o.orgCalls, errb.String())
	}
	if during.IsZero() {
		t.Fatal("judgeGHSA set no overall deadline")
	}
	if !ghsaDeadline.IsZero() {
		t.Fatal("the deadline of a push leaked past it")
	}
}

// The push's overall deadline: past it every call is unread, the listing
// included, so the push is refused.
func TestDeadlineExceededRefuses(t *testing.T) {
	id := synthID("mpqr")
	now := time.Unix(1_000_000, 0)
	oldClock, oldDL := ghsaClock, ghsaDeadline
	ghsaClock = func() time.Time { return now }
	t.Cleanup(func() { ghsaClock, ghsaDeadline = oldClock, oldDL })

	// already over, or over this very instant: not one call
	o := &orgFake{pages: []string{list(entry(id, "published"))}}
	for _, dl := range []time.Time{now.Add(-time.Second), now} {
		ghsaDeadline = dl
		withOrg(t, o)
		if published(o, id) || o.orgCalls != 0 {
			t.Fatalf("passed after the deadline, %d org calls", o.orgCalls)
		}
	}
	// no deadline set (zero): no limit
	ghsaDeadline = time.Time{}
	if !published(o, id) {
		t.Fatal("a zero deadline must not limit")
	}

	// over in the middle of the listing: page 2 holds the id and is never read
	ghsaDeadline = now.Add(ghsaTotal)
	o = &orgFake{pages: []string{fullPage(synthID("vwxc")), fullPage(id)}}
	o.onOrg = func() { now = now.Add(ghsaTotal + time.Second) }
	withOrg(t, o)
	if published(o, id) || o.orgCalls != 1 {
		t.Fatalf("a listing running past the deadline passed, %d org calls", o.orgCalls)
	}
}

func TestRealAPIReturnsHeadersAndRefusesAURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://x/y>; rel="next"`)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tok, []byte("sekret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldBase, oldTok := ghsaBase, ghsaTokenPath
	t.Cleanup(func() { ghsaBase, ghsaTokenPath = oldBase, oldTok })
	ghsaBase, ghsaTokenPath = srv.URL, func() string { return tok }
	_, h, _, err := realGHSAAPI("/x")
	if err != nil || h.Get("Link") == "" {
		t.Fatalf("headers lost: %v %v", h, err)
	}
	if _, _, _, err := realGHSAAPI(srv.URL + "/x"); err == nil {
		t.Fatal("an absolute URL must be refused: the token goes to the API base only")
	}
	// "@host/x" appended to the base would make the base the userinfo and
	// host the target: the token would go there
	var evilHits int
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { evilHits++ }))
	defer evil.Close()
	if _, _, _, err := realGHSAAPI("@" + strings.TrimPrefix(evil.URL, "http://") + "/x"); err == nil || evilHits != 0 {
		t.Fatalf("a path not starting with / reached another host: %d hits, %v", evilHits, err)
	}
}

// A body past the cap is an error, never a silently cut (and so garbled or,
// worse, valid-looking) document; one under it is read whole.
func TestRealAPIBodyCapIsAnError(t *testing.T) {
	size := ghsaMaxBody + 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := size
		if r.URL.Path == "/small" {
			n = 2 << 20 // a 100-entry page of ~20 kB entries: over the old 1 MiB cap
		}
		_, _ = w.Write(bytes.Repeat([]byte(" "), n))
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tok, []byte("sekret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldBase, oldTok := ghsaBase, ghsaTokenPath
	t.Cleanup(func() { ghsaBase, ghsaTokenPath = oldBase, oldTok })
	ghsaBase, ghsaTokenPath = srv.URL, func() string { return tok }
	if _, _, b, err := realGHSAAPI("/small"); err != nil || len(b) != 2<<20 {
		t.Fatalf("a 2 MiB body: %d bytes, %v", len(b), err)
	}
	size = ghsaMaxBody
	if _, _, b, err := realGHSAAPI("/exact"); err != nil || len(b) != ghsaMaxBody {
		t.Fatalf("a body of exactly the cap must be read: %d bytes, %v", len(b), err)
	}
	size = ghsaMaxBody + 1
	if _, _, _, err := realGHSAAPI("/big"); err == nil {
		t.Fatal("a body over the cap was returned")
	}
	// and the listing reading it stays unread
	if (&siblingCache{owner: "o"}).published(synthID("mpqr")) {
		t.Fatal("a truncated listing passed")
	}
}

func TestOrgListingIsNotAskedAfterANon404Global(t *testing.T) {
	o := &orgFake{pages: []string{list(entry(synthID("mpqr"), "published"))}}
	old := ghsaAPI
	ghsaAPI = func(p string) (int, http.Header, []byte, error) {
		if strings.HasPrefix(p, "/advisories/") {
			return 403, nil, nil, nil
		}
		return o.get(p)
	}
	t.Cleanup(func() { ghsaAPI = old })
	if advisoryPublished("o", "r", synthID("mpqr"), nil) || o.orgCalls != 0 {
		t.Fatalf("global 403 must stay unread, org calls %d", o.orgCalls)
	}
}
