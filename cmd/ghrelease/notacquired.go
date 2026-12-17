package main

// A job no runner ever acquired is not a red CI.
//
// On 2026-12-17 `ghrelease go-zpkg/zpkb 627 v0.152.0` merged the pull request
// and then refused to tag: the macos-26 job of main's run 50081936717 had sat
// unscheduled for ~15 minutes and was cancelled by GitHub, with no step and no
// runner. That says nothing about the code (go-fleettools/fleettools#363).
//
// Sources, opened before this was written:
//
//   - GitHub REST, "List jobs for a workflow run",
//     GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs,
//     https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run
//     job fields: status, conclusion (nullable), runner_id / runner_name /
//     runner_group_name (nullable: null while no runner is assigned), steps[].
//   - GitHub REST, "Re-run failed jobs from a workflow run",
//     POST /repos/{owner}/{repo}/actions/runs/{run_id}/rerun-failed-jobs,
//     https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run
//     answers 201 and starts a new ATTEMPT of the same run (run_attempt).
//
// The classifier is waiver.NeverStarted (no runner_id, no runner_name, no step
// started: the rule --waive already uses), narrowed to conclusion "cancelled"
// with ZERO steps, the signature GitHub leaves when it gives up on scheduling.
// A cancelled job that has steps, or any runner, is a job that started.

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-gitsafe/gitsafe/waiver"
)

// isNotAcquired reports whether j is a job that no runner acquired.
func isNotAcquired(j waiver.Job) bool {
	if j.Status != "completed" || j.Conclusion != "cancelled" || len(j.Steps) != 0 {
		return false
	}
	ok, _ := waiver.NeverStarted(j)
	return ok
}

// notAcquiredFailures reads the jobs of the failed runs. It returns the
// not-acquired jobs (named, with their run) and ok=true when EVERY non-green job
// of EVERY failed run is one. When ok is false, why says what is really red.
func notAcquiredFailures(token, repo string, failed []workflowRun) (jobs []string, ok bool, why string) {
	get := getJSON(token)
	for _, r := range failed {
		all, err := waiver.RunJobs(get, apiBase, repo, r.ID)
		if err != nil {
			return nil, false, fmt.Sprintf("the jobs of run %q could not be read: %v", r.Name, err)
		}
		bad := 0
		for _, j := range all {
			if j.Status == "completed" && (j.Conclusion == "success" || j.Conclusion == "skipped" || j.Conclusion == "neutral") {
				continue
			}
			bad++
			if !isNotAcquired(j) {
				return nil, false, fmt.Sprintf("job %q of run %q is %s", j.Name, r.Name, orNone(j.Conclusion, j.Status))
			}
			jobs = append(jobs, fmt.Sprintf("job %q of run %q (%s)", j.Name, r.Name, r.HTMLURL))
		}
		if bad == 0 {
			return nil, false, fmt.Sprintf("run %q failed but none of its jobs is red", r.Name)
		}
	}
	return jobs, true, ""
}

// rerunFailed asks GitHub to re-run the failed jobs of each run.
func rerunFailed(token, repo string, runs []workflowRun, b *budget) error {
	for _, r := range runs {
		resp, err := api(token, http.MethodPost, fmt.Sprintf("%s/repos/%s/actions/runs/%d/rerun-failed-jobs", apiBase, repo, r.ID), nil)
		if err != nil {
			return err
		}
		b.noteREST(resp.Header)
		if resp.StatusCode != http.StatusCreated {
			err = refused(fmt.Sprintf("re-running the failed jobs of run %d", r.ID), resp)
		}
		resp.Body.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func bullets(items []string) string {
	return "  " + strings.Join(items, "\n  ") + "\n"
}
