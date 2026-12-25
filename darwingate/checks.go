package darwingate

import (
	"cmp"
	"regexp"
	"slices"

	"github.com/go-gitsafe/gitsafe/waiver"
)

// Check is one check run of a commit. For a GitHub Actions job its ID is the
// job's ID.
type Check struct {
	ID         int64
	Name       string
	Conclusion string
}

// macName only ORDERS the jobs that are asked for, so the usual case costs one
// call. What a job runs on is decided by its labels.
var macName = regexp.MustCompile(`(?i)mac ?os|darwin|osx`)

// MacOSJob returns the name of the first of checks whose job asked for a macOS
// runner, or "". The error, if any, is from a check whose job could not be read
// (it may not be an Actions job at all); it matters only when nothing was found.
func MacOSJob(get waiver.Getter, api, repo string, checks []Check) (string, error) {
	rank := func(c Check) int {
		if macName.MatchString(c.Name) {
			return 0
		}
		return 1
	}
	sorted := slices.Clone(checks)
	slices.SortStableFunc(sorted, func(a, b Check) int { return cmp.Compare(rank(a), rank(b)) })
	var unread error
	for _, c := range sorted {
		job, err := waiver.FetchJob(get, api, repo, c.ID)
		if err != nil {
			unread = err
			continue
		}
		if IsMacOS(job.Labels) {
			return c.Name, nil
		}
	}
	return "", unread
}
