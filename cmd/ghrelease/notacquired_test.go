package main

import (
	"fmt"
	"strings"
	"testing"
)

// naRun is run 7 listed at the given attempt.
func naRun(status, conclusion string, attempt int) string {
	c := "null"
	if conclusion != "" {
		c = `"` + conclusion + `"`
	}
	return fmt.Sprintf(`{"id":7,"name":"ci","status":%q,"conclusion":%s,"head_sha":%q,"html_url":"https://github.com/o/r/actions/runs/7","run_attempt":%d}`,
		status, c, mergeSHA, attempt)
}

// naJob is a completed job with the given conclusion, runner_name and steps JSON.
func naJob(name, conclusion, runnerName, steps string) string {
	return fmt.Sprintf(`{"id":1,"name":%q,"status":"completed","conclusion":%q,"runner_id":null,"runner_name":%s,"runner_group_name":null,"steps":%s}`,
		name, conclusion, runnerName, steps)
}

func naJobs(jobs ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"jobs":[%s]}`, len(jobs), strings.Join(jobs, ","))
}

var (
	greenJob = naJob("test (ubuntu)", "success", `"GitHub Actions 1"`, `[{"name":"s","status":"completed","conclusion":"success","started_at":"2026-12-17T10:00:00Z"}]`)
	naJob1   = naJob("test (macos)", "cancelled", "null", `[]`)
)

func naMain(script ...string) *waiveMain {
	g := newWaiveMain()
	g.open = false
	for _, s := range script {
		g.script = append(g.script, []string{s})
	}
	g.script = g.script[1:] // newWaiveMain's own first poll
	g.jobs = naJobs(greenJob, naJob1)
	return g
}

// The job no runner acquired is named, the failed jobs are re-run ONCE, the new
// attempt is waited for (the old attempt may still be listed for a poll), and
// a green second attempt is tagged.
func TestNotAcquiredIsRerunOnceThenTagged(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1), naRun("completed", "failure", 1), naRun("in_progress", "", 2), naRun("completed", "success", 2))
	code, out, errs := waiveScenario(t, g)
	if code != 0 || g.reruns != 1 || !g.tagged() {
		t.Fatalf("exit %d, reruns %d, tagged %v:\n%s\n%s", code, g.reruns, g.tagged(), out, errs)
	}
	if !strings.Contains(out, "NOT ACQUIRED") || !strings.Contains(out, `"test (macos)"`) || !strings.Contains(out, `run "ci"`) {
		t.Errorf("the job and its run are not named as NOT ACQUIRED:\n%s", out)
	}
}

// A second NOT ACQUIRED is refused, says so, and does not re-run again.
func TestNotAcquiredTwiceIsRefusedWithoutAThirdRun(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1), naRun("completed", "failure", 2))
	code, _, errs := waiveScenario(t, g)
	if code != 1 || g.tagged() || g.reruns != 1 || !strings.Contains(errs, "NOT ACQUIRED again") {
		t.Errorf("exit %d, reruns %d, tagged %v:\n%s", code, g.reruns, g.tagged(), errs)
	}
}

// A cancelled job that ran (a step, or a runner) is a failure, not a missing
// runner: refused as before, never re-run.
func TestACancelledJobThatStartedIsNotNotAcquired(t *testing.T) {
	for name, job := range map[string]string{
		"with a step":        naJob("test (macos)", "cancelled", "null", `[{"name":"Set up job","status":"completed","conclusion":"cancelled","started_at":""}]`),
		"with a started one": naJob("test (macos)", "cancelled", "null", `[{"name":"Set up job","status":"completed","conclusion":"success","started_at":"2026-12-17T10:00:00Z"}]`),
		"with a runner_name": naJob("test (macos)", "cancelled", `"GitHub Actions 9"`, `[]`),
	} {
		t.Run(name, func(t *testing.T) {
			g := naMain(naRun("completed", "failure", 1))
			g.jobs = naJobs(greenJob, job)
			code, _, errs := waiveScenario(t, g)
			if code != 1 || g.tagged() || g.reruns != 0 || !strings.Contains(errs, "CI on main failed") {
				t.Errorf("exit %d, reruns %d, tagged %v:\n%s", code, g.reruns, g.tagged(), errs)
			}
		})
	}
}

// Only a CANCELLED job can be not-acquired: a failed or timed-out job with no
// runner and no step is not re-run.
func TestOnlyACancelledJobIsNotAcquired(t *testing.T) {
	for _, conclusion := range []string{"failure", "timed_out"} {
		t.Run(conclusion, func(t *testing.T) {
			g := naMain(naRun("completed", "failure", 1))
			g.jobs = naJobs(greenJob, naJob("test (macos)", conclusion, "null", `[]`))
			code, _, errs := waiveScenario(t, g)
			if code != 1 || g.tagged() || g.reruns != 0 || !strings.Contains(errs, "CI on main failed") {
				t.Errorf("exit %d, reruns %d, tagged %v:\n%s", code, g.reruns, g.tagged(), errs)
			}
		})
	}
}

// A real failure beside a never-acquired job refuses with no re-run: the code
// is red whatever the runner did.
func TestRealFailureBesideNotAcquiredIsRefusedWithoutRerun(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1))
	g.jobs = naJobs(naJob("test (ubuntu)", "failure", `"GitHub Actions 1"`, `[{"name":"s","status":"completed","conclusion":"failure","started_at":"2026-12-17T10:00:00Z"}]`), naJob1)
	code, _, errs := waiveScenario(t, g)
	if code != 1 || g.tagged() || g.reruns != 0 || !strings.Contains(errs, "CI on main failed") {
		t.Errorf("exit %d, reruns %d, tagged %v:\n%s", code, g.reruns, g.tagged(), errs)
	}
}

// With a --waive in force the person chose that road: no re-run is made.
func TestAWaiverInForceMakesNoRerun(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1))
	code, out, errs := waiveScenario(t, g, "--waive", "test (macos)", "--evidence", prEvidence, "--main-evidence", mainEvidence)
	if g.reruns != 0 {
		t.Errorf("a re-run was requested under a waiver (exit %d):\n%s\n%s", code, out, errs)
	}
}

// A re-run GitHub refuses, or that never reaches it, ends the wait: nothing is
// tagged, the reason is printed, and the request is not repeated.
func TestARerunThatFailsIsNotTagged(t *testing.T) {
	for name, code := range map[string]int{"refused": 403, "dropped": -1} {
		t.Run(name, func(t *testing.T) {
			g := naMain(naRun("completed", "failure", 1), naRun("completed", "success", 2))
			g.rerunCode = code
			c, _, errs := waiveScenario(t, g)
			if c != 1 || g.tagged() || g.reruns != 1 || !strings.Contains(errs, "re-running the failed jobs of run 7") && code == 403 || !strings.Contains(errs, "NOT tagging") {
				t.Errorf("exit %d, reruns %d, tagged %v:\n%s", c, g.reruns, g.tagged(), errs)
			}
		})
	}
}

// Jobs that cannot be read are not known to be not-acquired: refused as a
// failure, no re-run.
func TestUnreadableJobsAreAFailureNotAMissingRunner(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1))
	g.jobsCode = 500
	c, _, errs := waiveScenario(t, g)
	if c != 1 || g.tagged() || g.reruns != 0 || !strings.Contains(errs, "CI on main failed") || !strings.Contains(errs, "could not be read") {
		t.Errorf("exit %d, reruns %d, tagged %v:\n%s", c, g.reruns, g.tagged(), errs)
	}
}

// A failed run none of whose jobs is red (nothing to call not-acquired) is
// refused, never re-run.
func TestAFailedRunWithNoRedJobIsNotRerun(t *testing.T) {
	g := naMain(naRun("completed", "failure", 1))
	g.jobs = naJobs(greenJob)
	c, _, errs := waiveScenario(t, g)
	if c != 1 || g.tagged() || g.reruns != 0 || !strings.Contains(errs, "CI on main failed") {
		t.Errorf("exit %d, reruns %d, tagged %v:\n%s", c, g.reruns, g.tagged(), errs)
	}
}
