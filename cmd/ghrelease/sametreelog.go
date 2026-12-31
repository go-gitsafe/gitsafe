package main

// What a job of the pull request really tested, read from its log. The API gives
// a run's head, not the base it was merged into, and a pull request can be
// retargeted after its run. actions/checkout leaves the answer in the log:
//
//	HEAD is now at be70aa6 Merge <head> into <base>

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const (
	maxLogLine = 1 << 20
	maxLog     = 256 << 20
)

const headIsNowAt = "HEAD is now at "

var checkedOutMerge = regexp.MustCompile(`^[0-9T:.Z-]+ HEAD is now at [0-9a-f]{7,40} Merge ([0-9a-f]{40}) into ([0-9a-f]{40})$`)

// tested proves that job id of the pull request ran on main's files. A
// definitive answer is kept; one we did not get is asked again.
func (s *sameTree) tested(id int64) error {
	if err, ok := s.logs[id]; ok {
		return err
	}
	err := s.readLog(id)
	var no noStandIn
	if err == nil || errors.As(err, &no) {
		if s.logs == nil {
			s.logs = map[int64]error{}
		}
		s.logs[id] = err
	}
	return err
}

func (s *sameTree) readLog(id int64) error {
	resp, err := api(s.token, http.MethodGet, fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", apiBase, s.repo, id), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return refused("asking GitHub for the log of a job", resp)
	}
	bases, err := checkouts(resp.Body, s.head)
	if err != nil {
		return err
	}
	for _, b := range bases {
		if b == s.parent {
			continue // load has shown that the head holds it
		}
		var cmp struct {
			BehindBy *int `json:"behind_by"`
		}
		if err := getJSON(s.token)(apiBase+"/repos/"+s.repo+"/compare/"+b+"..."+s.head, &cmp); err != nil {
			return err
		}
		if cmp.BehindBy == nil || *cmp.BehindBy != 0 {
			return noStandIn(fmt.Sprintf("the pull request's job tested %s merged into %s, which the head does not hold", short(s.head), short(b)))
		}
	}
	return nil
}

// checkouts returns the bases head was merged into, one per distinct base. Every
// checkout of the log must be such a merge, and there must be one.
func checkouts(log io.Reader, head string) ([]string, error) {
	lim := &io.LimitedReader{R: log, N: maxLog}
	sc := bufio.NewScanner(lim)
	sc.Buffer(make([]byte, 0, 64<<10), maxLogLine)
	var bases []string
	seen := map[string]bool{}
	for sc.Scan() {
		line := sc.Text()
		if !strings.Contains(line, headIsNowAt) {
			continue
		}
		m := checkedOutMerge.FindStringSubmatch(line)
		if m == nil || m[1] != head {
			return nil, noStandIn(fmt.Sprintf("the pull request's job checked out something that is not the merge of %s", short(head)))
		}
		if !seen[m[2]] {
			seen[m[2]] = true
			bases = append(bases, m[2])
		}
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) || lim.N <= 0 {
		return nil, noStandIn("the log of the pull request's job cannot be read whole")
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(bases) == 0 {
		return nil, noStandIn("the log of the pull request's job does not say which commit it checked out")
	}
	return bases, nil
}
