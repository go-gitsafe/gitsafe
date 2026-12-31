package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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

// stCover asks g's same-tree rule about main's run, times times, and returns
// the paths each call read, what it printed, and the rule itself. A panic is
// reported as a failure of the test, so that the other cases still speak.
func stCover(t *testing.T, g *waiveMain, run workflowRun, times int) (reads [][]string, said string, st *sameTree, ok bool) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("the rule panicked: %v", p)
		}
	}()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	old := httpDo
	t.Cleanup(func() { httpDo = old })
	httpDo = func(req *http.Request) (*http.Response, error) {
		p := req.URL.Path
		if p == "/repos/o/r/actions/runs" {
			p += "?" + req.URL.Query().Get("head_sha")
		}
		paths = append(paths, p)
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultClient.Do(req)
	}
	b := newBudget(0)
	// The wait for main's CI has begun: stMain's changes show from here on.
	if _, _, err := listRuns("t", "o/r", mergeSHA, "", b); err != nil {
		t.Fatal(err)
	}
	var errs bytes.Buffer
	st = &sameTree{token: "t", repo: "o/r", sha: mergeSHA, branch: "main", b: b, stderr: &errs}
	for range times {
		paths = nil
		_, ok = st.cover(run)
		reads = append(reads, paths)
	}
	return reads, errs.String(), st, ok
}

const stMainJobs = "/repos/o/r/actions/runs/7/jobs"

// stReads is everything the rule reads, in order, when nothing stops it.
var stReads = []string{stMainJobs, stPulls, stMerge, stHeadC, stCompare, stPRRuns, stFile, stPRJobs}

// Each check stops the rule where it stands: the reason printed is its own, and
// nothing after it is read. An answer GitHub did not give is asked again at the
// next poll; a definitive reason is not.
func TestSameTreeStopsAtTheFirstReason(t *testing.T) {
	push := workflowRun{ID: 7, Name: "ci", Path: stPath, Event: "push"}
	dispatched, dynamic := push, push
	dispatched.Event = "workflow_dispatch"
	dynamic.Path = "dynamic/pages/pages-build-deployment"
	for _, c := range []struct {
		name   string
		run    workflowRun
		change map[string]string
		last   string // the last path read
		reason string
		loaded bool
	}{
		{"no parent", push, map[string]string{stMerge: `{"commit":{"tree":{"sha":"` + stTree + `"}},"parents":[]}`}, stHeadC, "no readable parent", true},
		{"a parent that is not a sha", push, map[string]string{stMerge: stCommit(stTree, "x")}, stHeadC, "no readable parent", true},
		{"unread: pull requests", push, map[string]string{stPulls: stForbid}, stPulls, "403", false},
		{"unread: merge commit", push, map[string]string{stMerge: stForbid}, stMerge, "403", false},
		{"unread: head commit", push, map[string]string{stHeadC: stForbid}, stHeadC, "403", false},
		{"unread: compare", push, map[string]string{stCompare: stForbid}, stCompare, "403", false},
		{"unread: PR runs", push, map[string]string{stPRRuns: stForbid}, stPRRuns, "403", false},
		{"unread: workflow file", push, map[string]string{stFile: stForbid}, stFile, "403", true},
		{"unread: PR jobs", push, map[string]string{stPRJobs: stForbid}, stPRJobs, "403", true},
		{"main's run was dispatched", dispatched, nil, stPRRuns, `started by "workflow_dispatch"`, true},
		{"a workflow with no file", dynamic, nil, stPRRuns, "is not a file of the repository", true},
		{"no run on the PR", push, map[string]string{stPRRuns: stRuns()}, stPRRuns, "has no run of " + stPath, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			reads, said, st, ok := stCover(t, stMain("failure", c.change), c.run, 1)
			if t.Failed() {
				return
			}
			want := stReads[:slices.Index(stReads, c.last)+1]
			if ok || !slices.Equal(reads[0], want) {
				t.Errorf("covered %v after reading\n%q, want\n%q", ok, reads[0], want)
			}
			if strings.Count(said, "does not stand in") != 1 || !strings.Contains(said, c.reason) {
				t.Errorf("the reason is not %q:\n%s", c.reason, said)
			}
			if st.loaded != c.loaded {
				t.Errorf("loaded = %v, want %v", st.loaded, c.loaded)
			}
		})
	}
}

// Main's own jobs come first: when they cannot be read the reason is said, and
// when none of them needs the evidence nothing is read for it nor printed.
func TestSameTreeReadsMainFirst(t *testing.T) {
	push := workflowRun{ID: 7, Name: "ci", Path: stPath, Event: "push"}

	unread := stMain("failure", nil)
	unread.jobsCode = http.StatusForbidden
	reads, said, _, ok := stCover(t, unread, push, 1)
	if ok || !slices.Equal(reads[0], stReads[:1]) || !strings.Contains(said, "403") {
		t.Errorf("main's jobs unread: covered %v, read %q, said %q", ok, reads[0], said)
	}

	green := stMain("failure", map[string]string{"main jobs": naJobs(greenJob, stGreen("test (macos)"))})
	reads, said, _, ok = stCover(t, green, push, 1)
	if ok || !slices.Equal(reads[0], stReads[:1]) || said != "" {
		t.Errorf("main all green: covered %v, read %q, said %q", ok, reads[0], said)
	}
}

// The evidence is read once: a later poll asks only for main's jobs, which are
// what can still change. So is a definitive refusal, which is also said once.
func TestSameTreeReadsTheEvidenceOnce(t *testing.T) {
	push := workflowRun{ID: 7, Name: "ci", Path: stPath, Event: "push"}
	for name, c := range map[string]struct {
		change map[string]string
		first  []string
		ok     bool
		said   int
	}{
		"covered": {nil, stReads, true, 0},
		"refused": {map[string]string{stPulls: `[]`}, stReads[:2], false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			reads, said, _, ok := stCover(t, stMain("failure", c.change), push, 2)
			if t.Failed() {
				return
			}
			if ok != c.ok || !slices.Equal(reads[0], c.first) || !slices.Equal(reads[1], stReads[:1]) {
				t.Errorf("covered %v, read\n%q then\n%q", ok, reads[0], reads[1])
			}
			if n := strings.Count(said, "does not stand in"); n != c.said {
				t.Errorf("the reason was said %d time(s), want %d:\n%s", n, c.said, said)
			}
		})
	}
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
