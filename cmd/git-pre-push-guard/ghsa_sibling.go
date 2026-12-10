package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Bounds on the org listing: orgAdvisoryPage entries a page, at most
// orgAdvisoryPages pages, so a huge organisation costs a bounded number of
// requests. An id not found within them reads as not published.
const (
	orgAdvisoryPage  = 100
	orgAdvisoryPages = 10
)

// siblingAdvisoryPublished is true only on positive evidence: the id is listed,
// as published, among the repository advisories of the pushed repository's
// organisation. A repository advisory published in a SIBLING repository is not
// in the global database, yet it is public. Every other answer is "not
// published": 401, 403, 404 (a user-owned repository has no org), a rate limit,
// a timeout, an unreadable body, or an id beyond the page bound.
func siblingAdvisoryPublished(owner, id string) bool {
	for page := 1; page <= orgAdvisoryPages; page++ {
		path := "/orgs/" + url.PathEscape(owner) + "/security-advisories?state=published&per_page=" +
			strconv.Itoa(orgAdvisoryPage) + "&page=" + strconv.Itoa(page)
		st, body, err := ghsaAPI(path)
		if err != nil || st != http.StatusOK {
			return false
		}
		var list []struct {
			GHSAID      string  `json:"ghsa_id"`
			State       string  `json:"state"`
			PublishedAt *string `json:"published_at"`
		}
		if json.Unmarshal(body, &list) != nil {
			return false
		}
		for _, a := range list {
			if strings.EqualFold(a.GHSAID, id) {
				return a.State == "published" || (a.PublishedAt != nil && *a.PublishedAt != "")
			}
		}
		if len(list) < orgAdvisoryPage {
			return false
		}
	}
	return false
}
