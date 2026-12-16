package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ownCommitReads is how many times the pull request is re-read when the commit
// it names does not belong to it. GitHub computes merge_commit_sha after the
// merge, and a read that lands early can name a commit that is not the one the
// merge produced.
//
// The waits are 2, 4 and 6 s: 12 s in all, under the 15 s cap.
const ownCommitReads = 4

// errNotMergedYet is GitHub saying the pull request is not merged. Right after
// a merge it may only be a read that has not caught up.
var errNotMergedYet = errors.New("GitHub says the pull request is not merged")

// ⛔ On 2026-11-29 `ghrelease go-fleettools/fleettools 500 v0.196.0` merged
// #500 (db1568d) and tagged b95a592, the merge commit of #502, which another
// session had merged a moment before. The release said it was #500's and the
// tag lacked its code. The tag was taken from pulls/500 `merge_commit_sha` and
// nothing asked whether that commit was #500's.
//
// ownCommit asks it: the commit to tag must be one this pull request produced
// (GitHub lists the pull requests a commit belongs to; a squash or merge commit
// also names its number in its message). Otherwise the pull request is read
// again, and in the end nothing is tagged.

// commitPulls returns the numbers of the pull requests GitHub associates with
// the commit, and its message.
func commitPulls(token, repo, sha string) (nums []int, message string, err error) {
	resp, err := api(token, http.MethodGet,
		fmt.Sprintf("%s/repos/%s/commits/%s/pulls", apiBase, repo, sha), nil)
	if err != nil {
		return nil, "", err
	}
	var prs []struct {
		Number int `json:"number"`
	}
	if resp.StatusCode != http.StatusOK {
		err = refused("asking which pull requests the commit belongs to", resp)
		resp.Body.Close()
		return nil, "", err
	}
	err = json.NewDecoder(resp.Body).Decode(&prs)
	resp.Body.Close()
	if err != nil {
		return nil, "", err
	}
	for _, p := range prs {
		nums = append(nums, p.Number)
	}
	cr, err := api(token, http.MethodGet, fmt.Sprintf("%s/repos/%s/commits/%s", apiBase, repo, sha), nil)
	if err != nil {
		return nums, "", err
	}
	defer cr.Body.Close()
	if cr.StatusCode != http.StatusOK {
		return nums, "", refused("reading the commit", cr)
	}
	var c struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(cr.Body).Decode(&c); err != nil {
		return nums, "", err
	}
	return nums, c.Commit.Message, nil
}

// namesPull reports whether a commit message is a squash ("... (#N)") or merge
// ("Merge pull request #N from ...") commit of pull request n.
func namesPull(message string, n int) bool {
	first, _, _ := strings.Cut(message, "\n")
	return strings.HasSuffix(first, fmt.Sprintf("(#%d)", n)) ||
		strings.HasPrefix(first, fmt.Sprintf("Merge pull request #%d ", n))
}

// ownCommit returns the merge commit of pull request number, verified to be its
// own, or an error saying whose it is.
func ownCommit(token, repo string, number int) (sha, base string, err error) {
	var last error
	for i := 0; i < ownCommitReads; i++ {
		if i > 0 {
			sleep(time.Duration(i) * 2 * time.Second)
		}
		var merged bool
		merged, sha, base, err = mergeState(token, repo, number)
		if err != nil {
			return "", "", err
		}
		if !merged {
			// ⛔ The read right after a merge is eventually consistent: it said
			// merged:false for a pull request that read merged 30 s later
			// (2026-12-16). Re-read, bounded; fail closed at the end.
			last = errNotMergedYet
			continue
		}
		if sha == "" {
			return "", "", errors.New("GitHub gave no merge commit")
		}
		nums, msg, cerr := commitPulls(token, repo, sha)
		if cerr != nil {
			last = fmt.Errorf("could not verify that %s is the merge commit of %s#%d: %v", short(sha), repo, number, cerr)
			continue
		}
		own := namesPull(msg, number)
		for _, n := range nums {
			own = own || n == number
		}
		if own {
			return sha, base, nil
		}
		last = fmt.Errorf("GitHub names %s as the merge commit of %s#%d, but that commit belongs to pull request(s) %v, not to it", short(sha), repo, number, nums)
	}
	return "", "", last
}
