package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// orgFake answers the repository and global lookups with 404 and the org
// listing from pages (one JSON array body per page), or with orgStatus/orgErr.
type orgFake struct {
	pages     []string
	orgStatus int
	orgErr    error
	orgCalls  int
	paths     []string
}

func (o *orgFake) get(path string) (int, []byte, error) {
	switch {
	case strings.HasPrefix(path, "/orgs/"):
		o.orgCalls++
		o.paths = append(o.paths, path)
		if o.orgErr != nil {
			return 0, nil, o.orgErr
		}
		if o.orgStatus != 0 {
			// a well-formed list naming the id as published: only the status
			// can make the answer unread
			return o.orgStatus, []byte("[" + entry(synthID("mpqr"), "published") + "]"), nil
		}
		for i, p := range o.pages {
			if strings.HasSuffix(path, fmt.Sprintf("&page=%d", i+1)) {
				return 200, []byte(p), nil
			}
		}
		return 200, []byte(`[]`), nil
	case strings.Contains(path, "/security-advisories/"), strings.HasPrefix(path, "/advisories/"):
		return 404, nil, nil
	}
	return 200, []byte(`{"private":false}`), nil
}

func withOrg(t *testing.T, o *orgFake) {
	t.Helper()
	old := ghsaAPI
	ghsaAPI = o.get
	t.Cleanup(func() { ghsaAPI = old })
}

func entry(id, state string) string {
	return fmt.Sprintf(`{"ghsa_id":%q,"state":%q}`, id, state)
}

func TestSiblingPublishedAdvisoryPasses(t *testing.T) {
	id := synthID("mpqr")
	o := &orgFake{pages: []string{"[" + entry(synthID("vwxc"), "published") + "," + entry(strings.ToLower(id), "published") + "]"}}
	withOrg(t, o)
	if !advisoryPublished("o", "r", id) {
		t.Fatal("a sibling's published advisory must pass")
	}
	if o.orgCalls != 1 || !strings.Contains(o.paths[0], "/orgs/o/security-advisories") {
		t.Fatalf("paths %v", o.paths)
	}
}

func TestSiblingDraftOrTriageIsRefused(t *testing.T) {
	id := synthID("mpqr")
	for _, st := range []string{"draft", "triage", "closed"} {
		withOrg(t, &orgFake{pages: []string{"[" + entry(id, st) + "]"}})
		if advisoryPublished("o", "r", id) {
			t.Fatalf("state %s passed", st)
		}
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
		if advisoryPublished("o", "r", id) {
			t.Fatalf("%s: passed", name)
		}
	}
}

func TestOrgListingIsBounded(t *testing.T) {
	id := synthID("mpqr")
	full := make([]string, 0, orgAdvisoryPage)
	for i := 0; i < orgAdvisoryPage; i++ {
		full = append(full, entry(synthID("vwxc"), "published"))
	}
	page := "[" + strings.Join(full, ",") + "]"
	pages := make([]string, orgAdvisoryPages+1)
	for i := range pages {
		pages[i] = page
	}
	pages[orgAdvisoryPages] = "[" + entry(id, "published") + "]" // beyond the bound
	o := &orgFake{pages: pages}
	withOrg(t, o)
	if advisoryPublished("o", "r", id) {
		t.Fatal("an id past the page bound passed")
	}
	if o.orgCalls != orgAdvisoryPages {
		t.Fatalf("%d org calls, want %d", o.orgCalls, orgAdvisoryPages)
	}
	// and an id on the last allowed page is still found
	pages[orgAdvisoryPages-1] = "[" + entry(id, "published") + "," + strings.Join(full[1:], ",") + "]"
	if !advisoryPublished("o", "r", id) {
		t.Fatal("an id on the last allowed page was missed")
	}
}

func TestAShortPageEndsTheListing(t *testing.T) {
	o := &orgFake{pages: []string{"[" + entry(synthID("vwxc"), "published") + "]"}}
	withOrg(t, o)
	if advisoryPublished("o", "r", synthID("mpqr")) || o.orgCalls != 1 {
		t.Fatalf("org calls %d, want 1", o.orgCalls)
	}
}

func TestOrgListingIsNotAskedAfterANon404Global(t *testing.T) {
	o := &orgFake{pages: []string{"[" + entry(synthID("mpqr"), "published") + "]"}}
	old := ghsaAPI
	ghsaAPI = func(p string) (int, []byte, error) {
		if strings.HasPrefix(p, "/advisories/") {
			return 403, nil, nil
		}
		return o.get(p)
	}
	t.Cleanup(func() { ghsaAPI = old })
	if advisoryPublished("o", "r", synthID("mpqr")) || o.orgCalls != 0 {
		t.Fatalf("global 403 must stay unread, org calls %d", o.orgCalls)
	}
}
