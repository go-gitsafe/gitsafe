package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// Bounds on the org listing: orgAdvisoryPage entries a request, at most
// orgAdvisoryPages requests per push (all ids together), so a huge organisation
// costs a bounded number of calls. GET /orgs/{org}/security-advisories is
// CURSOR-paginated (before/after, in the Link header): it has no `page`
// parameter and ignores one. Reaching the bound without finding an id leaves
// that id UNREAD, so it is refused, like any other unreadable answer.
const (
	orgAdvisoryPage  = 100
	orgAdvisoryPages = 10
)

// siblingCache reads the published repository advisories of an organisation
// lazily, once per push: a page is fetched only while an id asked for is not
// yet found, and what was read serves every later id.
type siblingCache struct {
	owner   string
	repo    string // the pushed repository, already asked: never asked again
	started bool
	pages   int
	next    string // path+query of the next page; "" once the listing ended
	done    bool   // listing read to its end
	failed  bool   // a request, status, body or bound left the rest unread
	seen    map[string]bool
	cited   map[string][]string // id -> owner/repo of the advisory URLs citing it
	why     map[string][]string // id -> what each cited repository answered
}

// published is true only on positive evidence: the id is listed, as published,
// among the repository advisories of the pushed repository's organisation. A
// repository advisory published in a SIBLING repository is not in the global
// database, yet it is public. Every other answer is "not published": 401, 403
// (the listing is for organisation owners and security managers only), 404 (a
// user-owned repository has no org), a rate limit, a timeout, the push's
// deadline, an unreadable or truncated body, or an id beyond the page bound.
func (c *siblingCache) published(id string) bool {
	key := strings.ToLower(id)
	// first the repositories the text cites by URL, in any organisation
	if c.citedPublished(id) {
		return true
	}
	// one pass per page, plus the one that finds the end or the bound: the loop
	// cannot spin, whatever fetch answers.
	for i := 0; i <= orgAdvisoryPages+1; i++ {
		if c.seen[key] {
			return true
		}
		if c.done || c.failed || !c.fetch() {
			return c.seen[key]
		}
	}
	return false
}

// fetch reads one more page; false when there is nothing more to read.
func (c *siblingCache) fetch() bool {
	var path string
	switch {
	case !c.started:
		c.started = true
		path = "/orgs/" + url.PathEscape(c.owner) + "/security-advisories?state=published&per_page=100"
	case c.next != "":
		path = c.next
	default:
		c.done = true
		return false
	}
	if c.pages >= orgAdvisoryPages {
		c.failed = true // the bound, not the end: the rest is unread
		return false
	}
	c.pages++
	st, hdr, body, err := ghsaCall(path)
	if err != nil || st != http.StatusOK {
		c.failed = true
		return false
	}
	var list []struct {
		GHSAID      string  `json:"ghsa_id"`
		State       string  `json:"state"`
		PublishedAt *string `json:"published_at"`
	}
	if json.Unmarshal(body, &list) != nil {
		c.failed = true
		return false
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	for _, a := range list {
		// withdrawn advisories keep published_at: once public, always public.
		if a.State == "published" || (a.PublishedAt != nil && *a.PublishedAt != "") {
			c.seen[strings.ToLower(a.GHSAID)] = true
		}
	}
	// a next link this guard will not follow reads as the end: what lies
	// behind it stays unread, hence refused
	c.next, _ = nextPath(hdr)
	return true
}

// nextPath returns the path+query of the rel="next" Link of a response, ""
// when there is none (the end of the listing), and false when there is one
// that is not on the API host: the token is never sent anywhere else.
func nextPath(h http.Header) (string, bool) {
	for _, v := range h.Values("Link") {
		for _, part := range strings.Split(v, ",") {
			target, params, ok := strings.Cut(strings.TrimSpace(part), ">")
			if !ok || !strings.HasPrefix(target, "<") || !relNext(params) {
				continue
			}
			u, err := url.Parse(target[1:])
			base, berr := url.Parse(ghsaBase)
			if err != nil || berr != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || !strings.HasPrefix(u.Path, "/") {
				return "", false
			}
			return u.RequestURI(), true
		}
	}
	return "", true
}

func relNext(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, "rel") {
			for _, r := range strings.Fields(strings.Trim(v, `"`)) {
				if strings.EqualFold(r, "next") {
					return true
				}
			}
		}
	}
	return false
}
