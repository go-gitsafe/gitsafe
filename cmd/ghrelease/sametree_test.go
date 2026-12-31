package main

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	stHead   = "e6d8dc060c83982a14057eb2a576ce1ec32e5c22"
	stParent = "15237dcabe911e1320c01226c9bba2da618ec86a"
	stTree   = "800907ed63cf36e9d63d229c4a8d9784f3338e06"
	stOther  = "1111111111111111111111111111111111111111"
	stPath   = ".github/workflows/ci.yml"

	stPulls    = "/repos/o/r/commits/" + mergeSHA + "/pulls"
	stMerge    = "/repos/o/r/commits/" + mergeSHA
	stHeadC    = "/repos/o/r/commits/" + stHead
	stCompare  = "/repos/o/r/compare/" + stParent + "..." + stHead
	stFile     = "/repos/o/r/contents/" + stPath
	stPRRuns   = "/repos/o/r/actions/runs?" + stHead // the listing of the PR head
	stPRJobs   = "/repos/o/r/actions/runs/9/jobs"
	stForbid   = "403"
	stWorkflow = "on: [push, pull_request]\njobs:\n  test:\n    runs-on: ${{ matrix.os }}\n"
)

// stRun is a workflow run with the fields the same-tree rule reads.
func stRun(id int, path, event, status, conclusion, sha string) string {
	c := "null"
	if conclusion != "" {
		c = `"` + conclusion + `"`
	}
	return fmt.Sprintf(`{"id":%d,"name":"ci","path":%q,"event":%q,"status":%q,"conclusion":%s,"head_sha":%q,"html_url":"https://github.com/o/r/actions/runs/%d","run_attempt":1}`,
		id, path, event, status, c, sha, id)
}

func stRuns(runs ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ","))
}

func stCommit(tree, parent string) string {
	return fmt.Sprintf(`{"commit":{"message":"x","tree":{"sha":%q}},"parents":[{"sha":%q}]}`, tree, parent)
}

func stContents(text string) string {
	return fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(text)))
}

func stPull(number int, merge, head, base, mergedAt string) string {
	return fmt.Sprintf(`{"number":%d,"merge_commit_sha":%q,"merged_at":%s,"head":{"sha":%q},"base":{"ref":%q}}`, number, merge, mergedAt, head, base)
}

// A job still in the queue: no runner, no step, no conclusion.
const stQueued = `{"id":1,"name":"test (macos)","status":"queued","conclusion":null,"runner_id":null,"runner_name":null,"steps":[]}`

func stGreen(name string) string {
	return naJob(name, "success", `"GitHub Actions 1"`, `[{"name":"s","status":"completed","conclusion":"success","started_at":"2026-12-31T10:00:00Z"}]`)
}

// stMain is a repository whose pull request 3 was squash-merged with the tree
// it was tested with, all green; on main the macOS job has no runner. status is
// main's run: "failure" (GitHub gave up on the job) or "queued" (it still waits).
func stMain(state string, change map[string]string) *waiveMain {
	g := naMain(stRun(7, stPath, "push", "completed", "failure", mergeSHA))
	if state == "queued" {
		g = naMain(stRun(7, stPath, "push", "in_progress", "", mergeSHA))
		g.jobs = naJobs(greenJob, stQueued)
	}
	routes := map[string]string{
		stPulls:   `[` + stPull(3, mergeSHA, stHead, "main", `"2026-12-31T14:00:00Z"`) + `]`,
		stMerge:   stCommit(stTree, stParent),
		stHeadC:   stCommit(stTree, stParent),
		stCompare: `{"status":"ahead","ahead_by":1,"behind_by":0}`,
		stFile:    stContents(stWorkflow),
		stPRRuns:  stRuns(stRun(9, stPath, "pull_request", "completed", "success", stHead)),
		stPRJobs:  naJobs(stGreen("test (ubuntu)"), stGreen("test (macos)")),
	}
	changed := map[string]string{}
	for k, v := range change {
		if k == "main jobs" {
			g.jobs = v
			continue
		}
		if _, ok := routes[k]; !ok {
			panic("no such route: " + k)
		}
		changed[k] = v
	}
	// ghrelease checks the merge commit before it waits for main's CI, with some
	// of the same reads. A change shows only once that wait has begun, so that it
	// is the same-tree rule that meets it and not the earlier check.
	var waiting atomic.Bool
	g.extra = func(w http.ResponseWriter, r *http.Request) bool {
		key := r.URL.Path
		if key == "/repos/o/r/actions/runs" {
			switch r.URL.Query().Get("head_sha") {
			case stHead:
				key = stPRRuns
			case mergeSHA:
				waiting.Store(true)
			}
		}
		body, ok := routes[key]
		if v, is := changed[key]; is && waiting.Load() {
			body = v
		}
		if !ok || r.Method != http.MethodGet {
			return false
		}
		if body == stForbid {
			w.WriteHeader(http.StatusForbidden)
			body = `{"message":"no"}`
		}
		fmt.Fprint(w, body)
		return true
	}
	return g
}

// The job no runner took on main passed on the pull request, on the same files:
// the commit is tagged, nothing is re-run, and the output names the evidence.
func TestSameTreeLendsThePullRequestsJob(t *testing.T) {
	for _, state := range []string{"failure", "queued"} {
		t.Run(state, func(t *testing.T) {
			g := stMain(state, nil)
			code, out, errs := waiveScenario(t, g)
			if code != 0 || !g.tagged() || g.reruns != 0 {
				t.Fatalf("exit %d, tagged %v, reruns %d:\n%s\n%s", code, g.tagged(), g.reruns, out, errs)
			}
			for _, want := range []string{`"test (macos)"`, "o/r#3", stTree[:7], "actions/runs/9", "did NOT run on main"} {
				if !strings.Contains(out, want) {
					t.Errorf("the output does not say %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "CI on main is green") {
				t.Errorf("a job that never ran on main is reported as green on main:\n%s", out)
			}
		})
	}
}

// A queued job is left time to get its runner before the evidence is used.
func TestSameTreeWaitsBeforeLendingToAQueuedJob(t *testing.T) {
	g := stMain("queued", nil)
	if code, _, errs := waiveScenario(t, g, "-wait-main", "5m"); code != 1 || g.tagged() {
		t.Errorf("exit %d, tagged %v before the queue grace:\n%s", code, g.tagged(), errs)
	}
}

// Every way the evidence can fail to hold, or to be read, leaves today's
// verdict: no tag.
func TestSameTreeRefusals(t *testing.T) {
	green := stRun(9, stPath, "pull_request", "completed", "success", stHead)
	pull := stPull(3, mergeSHA, stHead, "main", `"2026-12-31T14:00:00Z"`)
	both := naJobs(stGreen("test (ubuntu)"), stGreen("test (macos)"))
	for name, change := range map[string]map[string]string{
		"another tree":                     {stHeadC: stCommit(stOther, stParent)},
		"no tree in the answer":            {stHeadC: `{}`, stMerge: `{"parents":[{"sha":"` + stParent + `"}]}`},
		"no parent":                        {stMerge: `{"commit":{"tree":{"sha":"` + stTree + `"}},"parents":[]}`},
		"main moved under the PR":          {stCompare: `{"status":"diverged","ahead_by":1,"behind_by":2}`},
		"compare without behind_by":        {stCompare: `{"status":"ahead"}`},
		"no pull request":                  {stPulls: `[]`},
		"two pull requests":                {stPulls: `[` + pull + `,` + stPull(4, mergeSHA, stHead, "main", `"2026-12-31T14:00:00Z"`) + `]`},
		"a pull request not merged":        {stPulls: `[` + stPull(3, mergeSHA, stHead, "main", "null") + `]`},
		"merged as another commit":         {stPulls: `[` + stPull(3, stOther, stHead, "main", `"2026-12-31T14:00:00Z"`) + `]`},
		"merged into another branch":       {stPulls: `[` + stPull(3, mergeSHA, stHead, "dev", `"2026-12-31T14:00:00Z"`) + `]`},
		"a head that is not a sha":         {stPulls: `[` + stPull(3, mergeSHA, "x/../y", "main", `"2026-12-31T14:00:00Z"`) + `]`},
		"no run on the PR":                 {stPRRuns: stRuns()},
		"the PR run was a push":            {stPRRuns: stRuns(stRun(9, stPath, "push", "completed", "success", stHead))},
		"the PR ran another workflow":      {stPRRuns: stRuns(stRun(9, ".github/workflows/other.yml", "pull_request", "completed", "success", stHead))},
		"the PR run is red":                {stPRRuns: stRuns(stRun(9, stPath, "pull_request", "completed", "failure", stHead))},
		"the PR run is unfinished":         {stPRRuns: stRuns(stRun(9, stPath, "pull_request", "in_progress", "", stHead))},
		"one of two PR runs is red":        {stPRRuns: stRuns(stRun(8, stPath, "pull_request", "completed", "failure", stHead), green)},
		"more PR runs than were read":      {stPRRuns: `{"total_count":2,"workflow_runs":[` + green + `]}`},
		"the PR job was skipped":           {stPRJobs: naJobs(stGreen("test (ubuntu)"), naJob("test (macos)", "skipped", "null", `[]`))},
		"the PR has no such job":           {stPRJobs: naJobs(stGreen("test (ubuntu)"))},
		"two PR jobs of that name":         {stPRJobs: naJobs(stGreen("test (ubuntu)"), stGreen("test (macos)"), stGreen("test (macos)"))},
		"a PR job main never listed":       {stPRJobs: naJobs(stGreen("test (ubuntu)"), stGreen("test (macos)"), stGreen("after"))},
		"the workflow reads the event":     {stFile: stContents(stWorkflow + "    if: github.event_name == 'push'\n")},
		"the workflow reads the ref":       {stFile: stContents(stWorkflow + "    if: GitHub.Ref == 'refs/heads/main'\n")},
		"a script reads the ref":           {stFile: stContents(stWorkflow + "      - run: echo $GITHUB_REF_NAME\n")},
		"the workflow indexes github":      {stFile: stContents(stWorkflow + "    if: github['event_name'] == 'push'\n")},
		"the workflow dumps github":        {stFile: stContents(stWorkflow + "      - run: echo '${{ toJSON( github ) }}'\n")},
		"the workflow uses a secret":       {stFile: stContents(stWorkflow + "    env: {T: \"${{ secrets.T }}\"}\n")},
		"the workflow calls another":       {stFile: stContents(stWorkflow + "    uses: ./.github/workflows/x.yml\n")},
		"the workflow uses a local action": {stFile: stContents(stWorkflow + "      - uses: ./.github/actions/x\n")},
		"the workflow file is empty":       {stFile: stContents("")},
		"the workflow file is not base64":  {stFile: `{"encoding":"none","content":""}`},
		"unread: pull requests":            {stPulls: stForbid},
		"unread: merge commit":             {stMerge: stForbid},
		"unread: head commit":              {stHeadC: stForbid},
		"unread: compare":                  {stCompare: stForbid},
		"unread: workflow file":            {stFile: stForbid},
		"unread: PR runs":                  {stPRRuns: stForbid},
		"unread: PR jobs":                  {stPRJobs: stForbid},
	} {
		for _, state := range []string{"failure", "queued"} {
			t.Run(name+"/"+state, func(t *testing.T) {
				g := stMain(state, change)
				code, out, errs := waiveScenario(t, g)
				if code != 1 || g.tagged() {
					t.Fatalf("exit %d, tagged %v:\n%s\n%s", code, g.tagged(), out, errs)
				}
				if !strings.Contains(errs, "does not stand in") {
					t.Errorf("the reason is not given:\n%s", errs)
				}
				// GitHub giving up on the job still gets its one re-run.
				if want := map[string]int{"failure": 1}[state]; g.reruns != want {
					t.Errorf("%d re-run(s), want %d", g.reruns, want)
				}
			})
		}
	}
	// The control: the same shape with nothing changed IS tagged.
	if g := stMain("failure", map[string]string{stPRJobs: both}); true {
		if code, _, errs := waiveScenario(t, g); code != 0 {
			t.Errorf("the control is refused too, so the refusals above prove nothing:\n%s", errs)
		}
	}
}

// What main itself says comes first: a job that ran there and is not green, or
// is still running, is never covered by the pull request.
func TestSameTreeNeverCoversAJobThatRan(t *testing.T) {
	step := `[{"name":"s","status":"completed","conclusion":"failure","started_at":"2026-12-31T10:00:00Z"}]`
	for name, c := range map[string]struct{ state, jobs string }{
		"failed on main":                {"failure", naJobs(greenJob, naJob("test (macos)", "failure", `"GitHub Actions 9"`, step))},
		"cancelled while running":       {"failure", naJobs(greenJob, naJob("test (macos)", "cancelled", `"GitHub Actions 9"`, step))},
		"another job failed":            {"failure", naJobs(naJob("test (ubuntu)", "failure", `"GitHub Actions 9"`, step), naJob1)},
		"another job failed, one waits": {"queued", naJobs(naJob("test (ubuntu)", "failure", `"GitHub Actions 9"`, step), stQueued)},
		"queued but has a runner":       {"queued", naJobs(greenJob, strings.Replace(stQueued, `"runner_name":null`, `"runner_name":"r"`, 1))},
		"queued but has a runner id":    {"queued", naJobs(greenJob, strings.Replace(stQueued, `"runner_id":null`, `"runner_id":4`, 1))},
		"queued but has a step":         {"queued", naJobs(greenJob, strings.Replace(stQueued, `"steps":[]`, `"steps":[{"name":"s"}]`, 1))},
		"running":                       {"queued", naJobs(greenJob, strings.Replace(stQueued, `"queued"`, `"in_progress"`, 1))},
		"waiting for an approval":       {"queued", naJobs(greenJob, strings.Replace(stQueued, `"queued"`, `"waiting"`, 1))},
		"two main jobs of that name":    {"queued", naJobs(greenJob, stQueued, stQueued)},
	} {
		t.Run(name, func(t *testing.T) {
			g := stMain(c.state, map[string]string{"main jobs": c.jobs})
			if code, out, errs := waiveScenario(t, g); code != 1 || g.tagged() {
				t.Errorf("exit %d, tagged %v:\n%s\n%s", code, g.tagged(), out, errs)
			}
		})
	}
}

// A job skipped on main because the job it needs got no runner did not run
// either: it needs its own green job on the pull request.
func TestSameTreeSkippedDependent(t *testing.T) {
	skipped := naJob("after", "skipped", "null", `[]`)
	main := naJobs(greenJob, naJob1, skipped)
	for name, c := range map[string]struct {
		pr   string
		code int
	}{
		"green on the PR":        {stGreen("after"), 0},
		"skipped on the PR also": {skipped, 1},
	} {
		t.Run(name, func(t *testing.T) {
			g := stMain("failure", map[string]string{"main jobs": main,
				stPRJobs: naJobs(stGreen("test (ubuntu)"), stGreen("test (macos)"), c.pr)})
			if code, out, errs := waiveScenario(t, g); code != c.code || g.tagged() != (c.code == 0) {
				t.Errorf("exit %d, tagged %v:\n%s\n%s", code, g.tagged(), out, errs)
			}
		})
	}
}

// One run is covered, another is still running: the wait goes on for it, and
// its failure is still a refusal.
func TestSameTreeStillWaitsForTheOtherRuns(t *testing.T) {
	for conclusion, want := range map[string]int{"success": 0, "failure": 1} {
		t.Run(conclusion, func(t *testing.T) {
			g := stMain("failure", nil)
			lost := g.script[0][0]
			other := func(status, c string) string {
				return stRun(8, ".github/workflows/lint.yml", "push", status, c, mergeSHA)
			}
			g.script = [][]string{{lost, other("in_progress", "")}, {lost, other("completed", conclusion)}}
			if code, out, errs := waiveScenario(t, g); code != want || g.tagged() != (want == 0) || g.polls < 2 {
				t.Errorf("exit %d, tagged %v, polls %d:\n%s\n%s", code, g.tagged(), g.polls, out, errs)
			}
		})
	}
}
