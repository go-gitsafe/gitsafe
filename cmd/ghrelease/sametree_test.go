package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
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
	stLog      = "/repos/o/r/actions/jobs/1/logs"
	stCompare2 = "/repos/o/r/compare/" + stOther + "..." + stHead
	stAttempts = stMainJobs + "?all" // main's jobs over every attempt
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
// It was created when the test clock starts.
const stQueued = `{"id":1,"name":"test (macos)","status":"queued","conclusion":null,"created_at":"2026-11-04T12:00:00Z","runner_id":null,"runner_name":null,"steps":[]}`

// stCheckout is the line actions/checkout leaves in the log of a pull request's
// job, as GitHub serves it.
func stCheckout(head, base string) string {
	return "2026-12-31T14:48:42.3954190Z HEAD is now at be70aa6 Merge " + head + " into " + base + "\n"
}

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

		stLog:      "2026-12-31T14:48:40.0000000Z Syncing repository\n" + stCheckout(stHead, stParent) + "2026-12-31T14:50:00.0000000Z ok\n",
		stCompare2: `{"status":"ahead","ahead_by":4,"behind_by":0}`,
		stAttempts: "", // the same jobs as the latest attempt, unless changed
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
		if key == stMainJobs && r.URL.Query().Get("filter") == "all" {
			key = stAttempts
		}
		body, ok := routes[key]
		if key == stAttempts {
			body = g.jobs
		}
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
		if f := req.URL.Query().Get("filter"); f != "" {
			p += "?" + f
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
var stReads = []string{stMainJobs, stAttempts, stPulls, stMerge, stHeadC, stCompare, stPRRuns, stFile, stPRJobs, stLog}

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

		{"unread: attempts", push, map[string]string{stAttempts: stForbid}, stAttempts, "403", false},
		{"attempts without the job", push, map[string]string{stAttempts: naJobs(greenJob)}, stAttempts, `every attempt of main's run was asked for and job "test (macos)" is in none`, false},
		{"it failed in an earlier attempt", push, map[string]string{stAttempts: naJobs(greenJob, stFailed, naJob1)}, stAttempts, `job "test (macos)" got a runner on main`, false},
		{"it passed in an earlier attempt", push, map[string]string{stAttempts: naJobs(stGreen("test (macos)"), naJob1)}, stAttempts, `job "test (macos)" got a runner on main`, false},
		{"merged as several commits", push, map[string]string{stCompare: `{"behind_by":2}`}, stCompare, "was not up to date with main when it was merged", true},

		{"unread: log", push, map[string]string{stLog: stForbid}, stLog, "403", true},
		{"a log without a checkout", push, map[string]string{stLog: "2026-12-31T14:48:40.0000000Z ok\n"}, stLog, "does not say which commit it checked out", true},
		{"a checkout of another commit", push, map[string]string{stLog: "2026-12-31T14:48:40.0000000Z HEAD is now at be70aa6 a subject\n"}, stLog, "not the merge of " + stHead[:7], true},
		{"a checkout of another head", push, map[string]string{stLog: stCheckout(stOther, stParent)}, stLog, "not the merge of " + stHead[:7], true},
		{"a second checkout", push, map[string]string{stLog: stCheckout(stHead, stParent) + "2026-12-31T14:48:49.0000000Z HEAD is now at 1234567 a subject\n"}, stLog, "not the merge of " + stHead[:7], true},
		{"a line too long to read", push, map[string]string{stLog: strings.Repeat("x", 2<<20) + "\n" + stCheckout(stHead, stParent)}, stLog, "cannot be read whole", true},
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
		"refused": {map[string]string{stPulls: `[]`}, stReads[:3], false, 1},

		"refused by the log": {map[string]string{stLog: "no checkout\n"}, stReads, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			reads, said, _, ok := stCover(t, stMain("failure", c.change), push, 2)
			if t.Failed() {
				return
			}
			if ok != c.ok || !slices.Equal(reads[0], c.first) || !slices.Equal(reads[1], stReads[:2]) {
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

// The time is the job's own: one that entered the queue late, because it needed
// another job or was re-run, gets as long as the first.
func TestSameTreeCountsTheQueueFromTheJob(t *testing.T) {
	const created = `"created_at":"2026-11-04T12:00:00Z"`
	for name, c := range map[string]struct {
		created, wait string
		code          int
	}{
		"late, not yet":    {`"created_at":"2026-11-04T12:05:00Z"`, "13m", 1},
		"late, then lent":  {`"created_at":"2026-11-04T12:05:00Z"`, "25m", 0},
		"no creation time": {`"created_at":null`, "25m", 1},
		"unreadable time":  {`"created_at":"yesterday"`, "25m", 1},
	} {
		t.Run(name, func(t *testing.T) {
			g := stMain("queued", map[string]string{"main jobs": naJobs(greenJob, strings.Replace(stQueued, created, c.created, 1))})
			if code, _, errs := waiveScenario(t, g, "-wait-main", c.wait); code != c.code || g.tagged() != (c.code == 0) {
				t.Errorf("exit %d, tagged %v:\n%s", code, g.tagged(), errs)
			}
		})
	}
}

// stFailed is the job as it stands in an attempt where it ran and failed.
var stFailed = naJob("test (macos)", "failure", `"GitHub Actions 9"`, `[{"name":"s","status":"completed","conclusion":"failure","started_at":"2026-12-31T10:00:00Z"}]`)

// A re-run that finds no runner does not erase the attempt before it: a job that
// failed on main stays failed. One that never started in any attempt is lent.
func TestSameTreeReadsEveryAttempt(t *testing.T) {
	for name, c := range map[string]struct {
		state, attempts string
		code            int
	}{
		"failed, then not acquired":    {"failure", naJobs(greenJob, stFailed, naJob1), 1},
		"failed, then queued":          {"queued", naJobs(greenJob, stFailed, stQueued), 1},
		"not acquired twice":           {"failure", naJobs(greenJob, naJob1, naJob1), 0},
		"not acquired, then queued":    {"queued", naJobs(greenJob, naJob1, stQueued), 0},
		"another job failed, then not": {"failure", naJobs(naJob("test (ubuntu)", "failure", `"r"`, `[]`), greenJob, naJob1), 0},
		"more attempts than were read": {"failure", `{"total_count":101,"jobs":[` + naJob1 + `]}`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			g := stMain(c.state, map[string]string{stAttempts: c.attempts})
			if code, out, errs := waiveScenario(t, g); code != c.code || g.tagged() != (c.code == 0) {
				t.Errorf("exit %d, tagged %v:\n%s\n%s", code, g.tagged(), out, errs)
			}
		})
	}
}

// The pull request may have been retargeted: its run then tested the head merged
// into another base. A base the head already holds changes nothing; any other
// one does, whatever the head and main say today.
func TestSameTreeChecksTheBaseTheJobTested(t *testing.T) {
	log := stCheckout(stHead, stOther)
	for _, c := range []struct {
		name, compare, reason string
		ok                    bool
	}{
		{"an older main", `{"behind_by":0}`, "", true},
		{"another branch", `{"behind_by":3}`, "merged into " + short(stOther) + ", which the head does not hold", false},
		{"no answer", `{}`, "merged into " + short(stOther) + ", which the head does not hold", false},
		{"unread", stForbid, "403", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			push := workflowRun{ID: 7, Name: "ci", Path: stPath, Event: "push"}
			g := stMain("failure", map[string]string{stLog: log, stCompare2: c.compare})
			reads, said, _, ok := stCover(t, g, push, 1)
			if want := append(slices.Clone(stReads), stCompare2); ok != c.ok || !slices.Equal(reads[0], want) {
				t.Errorf("covered %v after reading\n%q, want\n%q", ok, reads[0], want)
			}
			if c.reason == "" && said != "" || !strings.Contains(said, c.reason) {
				t.Errorf("the reason is not %q:\n%s", c.reason, said)
			}
		})
	}
}

// GitHub not answering says nothing about the job: the error is handed on as it
// is, nothing more is read, and the next poll asks for the log again.
func TestSameTreeAsksAgainForALogItDidNotGet(t *testing.T) {
	defer func() {
		if p := recover(); p != nil {
			t.Errorf("no answer was read as one: %v", p)
		}
	}()
	down := errors.New("the network is down")
	var asked []string
	old := httpDo
	t.Cleanup(func() { httpDo = old })
	httpDo = func(req *http.Request) (*http.Response, error) {
		asked = append(asked, req.URL.Path)
		return nil, down
	}
	st := &sameTree{token: "t", repo: "o/r", head: stHead, parent: stParent}
	for n := 1; n <= 2; n++ {
		if err := st.tested(1); !errors.Is(err, down) {
			t.Errorf("poll %d: %v, want %v", n, err, down)
		}
		if len(asked) != n || asked[n-1] != stLog {
			t.Errorf("poll %d: asked for %q", n, asked)
		}
	}
}

// A log cut short may hide a second checkout: the one already read is not enough.
func TestCheckoutsOfALogCutShort(t *testing.T) {
	cut := errors.New("connection reset")
	bases, err := checkouts(io.MultiReader(strings.NewReader(stCheckout(stHead, stParent)), iotest.ErrReader(cut)), stHead)
	if !errors.Is(err, cut) || bases != nil {
		t.Errorf("bases %q, error %v, want none and %v", bases, err, cut)
	}
}

// What a workflow may contain is a list of what is known to be the same on a
// pull request and on main; the fragment returned is the one that is not.
func TestEventDependentText(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"if: github.actor == 'x'", "github.actor"},
		{"run: echo $GITHUB_ACTOR", "GITHUB_ACTOR"},
		{"if: github.triggering_actor == 'x'", "github.triggering_actor"},
		{"if: contains(github.*, 'push')", "github."},
		{"if: github.workflow_ref == 'x'", "github.workflow_ref"},
		{"if: github.sha == 'x'", "github.sha"},
		{"if: github.run_attempt == 1", "github.run_attempt"},
		{"run: echo $GITHUB_RUN_NUMBER", "GITHUB_RUN_NUMBER"},
		{"with: {token: '${{ github.token }}'}", "github.token"},
		{"if: github . event_name == 'push'", "github . event_name"},
		{"if: github['ref'] == 'x'", "github"},
		{"run: echo ${{ toJSON(github) }}", "github"},
		{"run: echo $GITHUB_", "GITHUB_"},
		{"run: |\n  # ${{ github.ref }}", "github.ref"},
		{"run: echo \"${{ git\\\n  hub.ref }}\"", "github.ref"},
		{"# a comment \\\n- uses: ./x", "uses: ./x"},
		{"# a comment\r- uses: ./x", "uses: ./x"},
		{"env: {T: '${{ secrets.T }}'}", "secrets"},
		{"if: vars.X == 'x'", "vars"},
		{`- "\x75ses": ./x`, `\x`},
		{`- "\u0075ses": ./x`, `\u`},
		{"- ? uses\n  : ./x", "?"},
		{`- "uses": ./x`, `"uses": ./x`},
		{"- uses: ./x", "uses: ./x"},
		{"- uses : ./x", "uses : ./x"},
		{"- {uses: ./x}", "uses: ./x}"},
		{"- uses:\n    ./x", "uses:"},
		{"- uses: *a", "uses: *a"},
		{"- uses: docker://alpine:3", "uses: docker://alpine:3"},
		{"- uses: actions/checkout", "uses: actions/checkout"},
		{"uses: o/r/.github/workflows/x.yml@v1", "uses: o/r/.github/workflows/x.yml@v1"},
		{"with: {ref: main}", "ref:"},
		{"with:\n    repository: o/x", "repository:"},
		{"name: &k uses\n*k : ./x", "*k :"},
		{"name: x\\\n- uses: ./x", "uses: ./x"},
		{"name: x\\\nuses: ./x", "uses: ./x"}, // joined, it reads xuses:
		{"run: |\n  cat <<E\n  # $GITHUB_REF\n  E", "GITHUB_REF"},

		{"- uses: actions/checkout@v7", ""},
		{"- uses: 'actions/cache/restore@v5' # pinned", ""},
		{"run: echo ${{ github.workspace }} >> $GITHUB_OUTPUT", ""},
		{"run: go install github.com/tetratelabs/wazero/cmd/wazero@v1.12.0", ""},
		{"run: cp .github/x \"$RUNNER_TEMP\"", ""},
		{"# runs on github.event_name too, uses: ./x", ""},
		{"name: a refusal, and FuzzParseLsRefs reuses: it", ""},
	} {
		if got := string(eventDependent.Find([]byte("on: push\n" + c.line + "\n"))); got != c.want {
			t.Errorf("%q: found %q, want %q", c.line, got, c.want)
		}
	}
}

// The merge moves the refs of the repository it lands in, so what a workflow
// takes from there by name is not what the pull request's run took.
func TestEventDependentOwnRepository(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"- uses: o/r@main", "o/r@main"},
		{"- uses: o/r/action@main", "o/r/action@main"},
		{"- uses: 'O/R/action@v1'", "O/R/action@v1"},
		{"- uses: \"o/\\\n    r/action@main\"", "o/r/action@main"},
		{"run: go install github.com/o/r/cmd/x@latest", "o/r/cmd/x@latest"},

		{"- uses: o/r2/action@main", ""},
		{"- uses: xo/r@main", ""},
		{"- uses: x-o/r@main", ""},
		{"- uses: o/x@main", ""},
		{"run: go test github.com/o/r/...", ""},
		{"# uses: o/r@main", ""},
	} {
		if got := string(eventDependent.FindOwn([]byte("on: push\n"+c.line+"\n"), "o/r")); got != c.want {
			t.Errorf("%q: found %q, want %q", c.line, got, c.want)
		}
	}
	if got := eventDependent.FindOwn([]byte("- uses: o/rxgo@main"), "o/r.go"); got != nil {
		t.Errorf("found %q: the dot of a repository's name is not any character", got)
	}
}

// The workflow this was written for, go-vcs/gitproto's own at v0.17.0, has to be
// accepted whole: a list that refuses it would leave the release waiting. One
// line that reads the event is enough to refuse it.
func TestEventDependentAcceptsARealWorkflow(t *testing.T) {
	text, err := os.ReadFile("testdata/gitproto-ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if got := eventDependent.Find(text); got != nil {
		t.Errorf("found %q in a workflow that does not read the event", got)
	}
	if got := eventDependent.FindOwn(text, "go-vcs/gitproto"); got != nil {
		t.Errorf("found %q in a workflow that takes nothing from its own repository", got)
	}
	if got := string(eventDependent.Find(append(text, "\n# ${{ github.ref }}\n"...))); got != "github.ref" {
		t.Errorf("found %q, want github.ref", got)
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
		"the workflow uses its own action": {stFile: stContents(stWorkflow + "      - uses: o/r/action@main\n")},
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
