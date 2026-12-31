package main

import (
	"fmt"
	"slices"

	"github.com/go-gitsafe/gitsafe/darwingate"
	"github.com/go-gitsafe/gitsafe/reviewgate"
	"github.com/go-gitsafe/gitsafe/waiver"
)

// judgeDarwin reads the module at a commit (package darwingate). A variable so
// the tests that are not about it can answer "no module".
var judgeDarwin = func(token, repo, sha string) (darwingate.Verdict, error) {
	return darwingate.Judge(func(u string, into any) error { return get(token, u, into) }, apiBase, token, repo, sha)
}

// macGate applies the macOS rule of package darwingate to the check runs of the
// head. all is every run; runs is what is left of them after --waive. It returns
// the runs the ordinary gate is to judge and the names of the macOS jobs it
// excused from it; why is a refusal, with code its exit status.
func macGate(token, repo, sha string, all, runs []checkRun, waived []string) (rest []checkRun, excused []string, why string, code int) {
	v, err := judgeDarwin(token, repo, sha)
	if err != nil {
		// Unread is not "portable".
		return nil, nil, fmt.Sprintf("UNREAD: whether the module has darwin-specific code is not known: %v", err), reviewgate.ExitUnread
	}
	if !v.Module {
		return runs, nil, "", 0
	}
	getter := func(u string, into any) error { return get(token, u, into) }
	if v.Darwin != "" {
		var candidates []darwingate.Check
		for _, r := range all {
			// A waived check counts: waivable has established it never started,
			// and the evidence is verified before anything is written.
			if r.Status == "completed" && (r.Conclusion == "success" || slices.Contains(waived, r.Name)) {
				candidates = append(candidates, darwingate.Check{ID: r.ID, Name: r.Name, Conclusion: r.Conclusion})
			}
		}
		name, err := darwingate.MacOSJob(getter, apiBase, repo, candidates)
		if name != "" {
			return runs, nil, "", 0
		}
		why = fmt.Sprintf("the module has darwin-specific code (%s) and no macOS job succeeded on head %s. "+
			"Add or re-run a macOS lane; if it was never started, --waive it with --evidence", v.Darwin, sha)
		if err != nil {
			why += fmt.Sprintf(" (a job could not be read: %v)", err)
		}
		return nil, nil, why, 1
	}
	succeeded := false
	for _, r := range runs {
		never := r.Status == "completed" && (r.Conclusion == "cancelled" || r.Conclusion == "failure")
		if never {
			// A job that cannot be read stays where it is, and refuses.
			if job, err := waiver.FetchJob(getter, apiBase, repo, r.ID); err == nil && darwingate.NotAcquiredMacOS(job) {
				excused = append(excused, r.Name)
				continue
			}
		}
		succeeded = succeeded || r.Conclusion == "success"
		rest = append(rest, r)
	}
	// With nothing else green, nothing at all was verified on this commit.
	if !succeeded {
		return runs, nil, "", 0
	}
	return rest, excused, "", 0
}
