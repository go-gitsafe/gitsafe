package main

// On the default branch, a macOS job no runner acquired does not hold back a
// module with no darwin-specific code (package darwingate, which states the
// rule). On the pull request's head, ghmerge applies it.

import (
	"fmt"
	"io"

	"github.com/go-gitsafe/gitsafe/darwingate"
	"github.com/go-gitsafe/gitsafe/waiver"
)

// judgeDarwin reads the module at a commit. A variable so tests answer it.
var judgeDarwin = func(token, repo, sha string) (darwingate.Verdict, error) {
	return darwingate.Judge(getJSON(token), apiBase, token, repo, sha)
}

// macExcuse remembers, across the polls of one wait, what was already read.
type macExcuse struct {
	portable *bool               // whether the module needs no macOS job; nil: not asked
	jobs     map[[2]int64]macRun // by run id and attempt
}

// macRun is what the jobs of one failed run say.
type macRun struct {
	excusable []string // the red jobs, when every one of them is a macOS job never acquired
	succeeded bool     // some job of the run succeeded
}

func (x *macExcuse) read(token, repo string, r workflowRun) macRun {
	key := [2]int64{r.ID, int64(r.RunAttempt)}
	if m, ok := x.jobs[key]; ok {
		return m
	}
	all, err := waiver.RunJobs(getJSON(token), apiBase, repo, r.ID)
	if err != nil {
		// Unread excuses nothing, and is not remembered.
		return macRun{}
	}
	var m macRun
	other := false
	for _, j := range all {
		switch {
		case j.Status == "completed" && j.Conclusion == "success":
			m.succeeded = true
		case j.Status == "completed" && (j.Conclusion == "skipped" || j.Conclusion == "neutral"):
		case darwingate.NotAcquiredMacOS(j):
			m.excusable = append(m.excusable, fmt.Sprintf("job %q of run %q", j.Name, r.Name))
		default:
			other = true
		}
	}
	if other {
		m.excusable = nil
	}
	if x.jobs == nil {
		x.jobs = map[[2]int64]macRun{}
	}
	x.jobs[key] = m
	return m
}

// apply takes out of failed the runs that are red only through macOS jobs no
// runner acquired, when the module at sha has no darwin-specific code and
// something else of the commit's CI did succeed. It returns the runs still
// failed, the runs excused and the names of their jobs.
func (x *macExcuse) apply(token, repo, sha string, runs, failed []workflowRun, stderr io.Writer) (still, excused []workflowRun, jobs []string) {
	succeeded := false
	for _, r := range runs {
		succeeded = succeeded || (r.Status == "completed" && r.Conclusion == "success")
	}
	for _, r := range failed {
		m := x.read(token, repo, r)
		succeeded = succeeded || m.succeeded
		if len(m.excusable) == 0 {
			still = append(still, r)
			continue
		}
		excused = append(excused, r)
		jobs = append(jobs, m.excusable...)
	}
	// With nothing green, nothing at all was verified on this commit.
	if len(excused) == 0 || !succeeded {
		return failed, nil, nil
	}
	if x.portable == nil {
		v, err := judgeDarwin(token, repo, sha)
		if err != nil {
			fmt.Fprintf(stderr, "ghrelease: whether the module has darwin-specific code is not known, so the macOS job is required: %v\n", err)
			return failed, nil, nil
		}
		portable := v.Module && v.Darwin == ""
		x.portable = &portable
	}
	if !*x.portable {
		return failed, nil, nil
	}
	return still, excused, jobs
}
