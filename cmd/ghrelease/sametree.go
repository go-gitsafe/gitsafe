package main

// A squash merge of an up-to-date pull request puts on main the very files the
// pull request was tested with: same git tree, another commit. When a job of
// main then gets no runner, its answer for those files already exists, on the
// pull request. This file decides when that answer may be used, and only for
// jobs that did not run on main: what main itself says always comes first.
//
// Why the pull request's run tested this tree. GitHub runs a `pull_request`
// workflow on "the last merge commit of the pull request merge branch"
// (https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows),
// not on the head. The two hold the same files when the head already contains
// the base: `behind_by` is 0 between the merge's parent and the head
// (https://docs.github.com/en/rest/commits/commits, compare). The run may be
// older than that, and the pull request retargeted since: the log of each job
// says which base it really tested (sametreelog.go).
//
// Same files is not the same run: a workflow can ask which event started it.
// Only a workflow made of what is the same in both is accepted
// (workflowtext.go). What this cannot see is a script or a third-party action
// that reads the event by itself.
//
// Job statuses, and `filter` defaulting to the latest attempt, which would hide
// a failure behind a re-run that found no runner:
// https://docs.github.com/en/rest/actions/workflow-jobs

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/waiver"
)

// queueGrace is how long a queued job of main is left to get its own runner,
// from its creation, before the pull request's answer is used instead.
var queueGrace = 10 * time.Minute

// workflowFile is a workflow kept in the repository, the only kind whose text
// can be read.
var workflowFile = regexp.MustCompile(`^\.github/workflows/[A-Za-z0-9._-]+\.ya?ml$`)

// noStandIn is a definitive reason: reading again would not change it. Any
// other error is an answer we did not get, asked again at the next poll.
type noStandIn string

func (n noStandIn) Error() string { return string(n) }

// lentJob is a job of main answered by the pull request.
type lentJob struct {
	name string
	url  string // the pull request's run
}

// sameTree holds the evidence for one merge commit, read when first needed.
type sameTree struct {
	token, repo, sha, branch string
	b                        *budget
	stderr                   io.Writer

	loaded bool
	never  error // the definitive refusal, once known
	number int
	tree   string
	head   string        // of the pull request
	parent string        // of the merge commit
	runs   []workflowRun // of the pull request's head

	jobs map[string]prJobs // by workflow path
	logs map[int64]error   // by job of the pull request: what its log proved
	said map[string]bool   // reasons already printed
}

type prJobs struct {
	url  string
	jobs []waiver.Job
}

// cover returns the jobs of run that the pull request answers for. ok is true
// only when every other job of run is green on main, so that the run needs
// nothing more. A reason is printed only when a job did need the evidence.
func (s *sameTree) cover(run workflowRun) (lent []lentJob, ok bool) {
	mine, err := waiver.RunJobs(getJSON(s.token), apiBase, s.repo, run.ID)
	if err != nil {
		s.say(run, err)
		return nil, false
	}
	var need []string
	count := map[string]int{}
	for _, j := range mine {
		count[j.Name]++
		switch {
		case j.Status == "completed" && (j.Conclusion == "success" || j.Conclusion == "neutral"):
		case neverRan(j):
			need = append(need, j.Name)
		default:
			return nil, false // it ran, or is running: main answers for itself
		}
	}
	if len(need) == 0 {
		return nil, false
	}
	for _, j := range mine {
		if j.Status == "queued" && !queuedLongEnough(j) {
			return nil, false // it may still get its runner
		}
	}
	if err := s.neverRanBefore(run, need); err != nil {
		s.say(run, err)
		return nil, false
	}
	theirs, err := s.prJobs(run)
	if err != nil {
		s.say(run, err)
		return nil, false
	}
	green := map[string]int{}
	seen := map[string]int{}
	id := map[string]int64{}
	for _, j := range theirs.jobs {
		seen[j.Name]++
		id[j.Name] = j.ID
		if j.Status == "completed" && j.Conclusion == "success" {
			green[j.Name]++
		}
		// A job that needs one still queued is not listed yet.
		if count[j.Name] == 0 {
			s.say(run, noStandIn(fmt.Sprintf("the pull request ran a job %q that main does not list", j.Name)))
			return nil, false
		}
	}
	for _, name := range need {
		if count[name] != 1 || seen[name] != 1 || green[name] != 1 {
			s.say(run, noStandIn(fmt.Sprintf("job %q: %d on main, %d on the pull request, %d of them green; it takes exactly one of each",
				name, count[name], seen[name], green[name])))
			return nil, false
		}
		if err := s.tested(id[name]); err != nil {
			s.say(run, err)
			return nil, false
		}
		lent = append(lent, lentJob{name: name, url: theirs.url})
	}
	return lent, true
}

// queuedLongEnough reports whether j has been in the queue for queueGrace. A
// creation time we cannot read is not a long one.
func queuedLongEnough(j waiver.Job) bool {
	at, err := time.Parse(time.RFC3339, j.CreatedAt)
	return err == nil && now().Sub(at) >= queueGrace
}

// neverRanBefore checks the jobs of need over every attempt of main's run: one
// that ran in any of them has main's own answer.
func (s *sameTree) neverRanBefore(run workflowRun, need []string) error {
	all, err := waiver.AllRunJobs(getJSON(s.token), apiBase, s.repo, run.ID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, j := range all {
		if slices.Contains(need, j.Name) && !neverRan(j) {
			return noStandIn(fmt.Sprintf("job %q got a runner on main", j.Name))
		}
		seen[j.Name] = true
	}
	for _, name := range need {
		if !seen[name] {
			return noStandIn(fmt.Sprintf("every attempt of main's run was asked for and job %q is in none", name))
		}
	}
	return nil
}

// neverRan reports whether j did not run on main: GitHub gave up finding it a
// runner, it was skipped, or it is still queued with nothing assigned.
func neverRan(j waiver.Job) bool {
	if isNotAcquired(j) || j.Status == "completed" && j.Conclusion == "skipped" {
		return true
	}
	return j.Status == "queued" && len(j.Steps) == 0 &&
		(j.RunnerID == nil || *j.RunnerID == 0) &&
		(j.RunnerName == nil || *j.RunnerName == "")
}

func (s *sameTree) say(run workflowRun, why error) {
	line := fmt.Sprintf("ghrelease: %s: the pull request's CI does not stand in: %v\n", run.Name, why)
	if !s.said[line] {
		if s.said == nil {
			s.said = map[string]bool{}
		}
		s.said[line] = true
		fmt.Fprint(s.stderr, line)
	}
}

// prJobs returns the jobs of the pull request's run of the same workflow as run.
func (s *sameTree) prJobs(run workflowRun) (prJobs, error) {
	if err := s.load(); err != nil {
		return prJobs{}, err
	}
	path, _, _ := strings.Cut(run.Path, "@")
	if got, ok := s.jobs[path]; ok {
		return got, nil
	}
	if run.Event != "push" {
		return prJobs{}, noStandIn(fmt.Sprintf("main's run was started by %q, not by the merge", run.Event))
	}
	if !workflowFile.MatchString(path) {
		return prJobs{}, noStandIn(fmt.Sprintf("workflow %q is not a file of the repository", path))
	}
	var last workflowRun
	for _, r := range s.runs {
		p, _, _ := strings.Cut(r.Path, "@")
		if p != path || r.Event != "pull_request" {
			continue
		}
		if r.Status != "completed" || r.Conclusion != "success" {
			return prJobs{}, noStandIn(fmt.Sprintf("the pull request's run is %s %s: %s", r.Status, r.Conclusion, r.HTMLURL))
		}
		if r.ID > last.ID {
			last = r
		}
	}
	if last.ID == 0 {
		return prJobs{}, noStandIn("the pull request has no run of " + path)
	}
	var file struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	get := getJSON(s.token)
	if err := get(fmt.Sprintf("%s/repos/%s/contents/%s?ref=%s", apiBase, s.repo, path, url.QueryEscape(s.sha)), &file); err != nil {
		return prJobs{}, err
	}
	text, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil || file.Encoding != "base64" || len(text) == 0 {
		return prJobs{}, noStandIn("the text of " + path + " could not be read")
	}
	if m := eventDependent.Find(text); m != nil {
		return prJobs{}, noStandIn(fmt.Sprintf("%s contains %q, so it may not do the same thing on a pull request and on main", path, m))
	}
	if m := eventDependent.FindOwn(text, s.repo); m != nil {
		return prJobs{}, noStandIn(fmt.Sprintf("%s takes %q from the released repository, and the merge may have changed it", path, m))
	}
	jobs, err := waiver.RunJobs(get, apiBase, s.repo, last.ID)
	if err != nil {
		return prJobs{}, err
	}
	if s.jobs == nil {
		s.jobs = map[string]prJobs{}
	}
	s.jobs[path] = prJobs{url: last.HTMLURL, jobs: jobs}
	return s.jobs[path], nil
}

// load proves, once, that the merge commit holds the tree its pull request was
// tested with.
func (s *sameTree) load() error {
	if s.loaded {
		return s.never
	}
	err := s.read()
	var no noStandIn
	if err == nil || errors.As(err, &no) {
		s.loaded, s.never = true, err
	}
	return err
}

func (s *sameTree) read() error {
	get := getJSON(s.token)
	base := apiBase + "/repos/" + s.repo
	var pulls []struct {
		Number   int     `json:"number"`
		Merge    string  `json:"merge_commit_sha"`
		MergedAt *string `json:"merged_at"`
		Head     struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := get(base+"/commits/"+s.sha+"/pulls", &pulls); err != nil {
		return err
	}
	if len(pulls) != 1 {
		return noStandIn(fmt.Sprintf("%d pull requests hold %s, not one", len(pulls), short(s.sha)))
	}
	p := pulls[0]
	if p.Merge != s.sha || p.MergedAt == nil || s.branch == "" || p.Base.Ref != s.branch || !waiver.IsFullSHA(p.Head.SHA) {
		return noStandIn(fmt.Sprintf("%s is not the merge of #%d into %s", short(s.sha), p.Number, s.branch))
	}
	type commit struct {
		Commit struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
		} `json:"commit"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	var merge, head commit
	if err := get(base+"/commits/"+s.sha, &merge); err != nil {
		return err
	}
	if err := get(base+"/commits/"+p.Head.SHA, &head); err != nil {
		return err
	}
	tree := merge.Commit.Tree.SHA
	if tree == "" || head.Commit.Tree.SHA != tree {
		return noStandIn(fmt.Sprintf("main holds tree %q and the head of #%d holds %q", short(tree), p.Number, short(head.Commit.Tree.SHA)))
	}
	if len(merge.Parents) == 0 || !waiver.IsFullSHA(merge.Parents[0].SHA) {
		return noStandIn("the merge commit has no readable parent")
	}
	var cmp struct {
		BehindBy *int `json:"behind_by"`
	}
	if err := get(base+"/compare/"+merge.Parents[0].SHA+"..."+p.Head.SHA, &cmp); err != nil {
		return err
	}
	// A rebase merge of several commits is refused here too: the parent of its
	// last commit is the one before it, which the head does not hold.
	if cmp.BehindBy == nil || *cmp.BehindBy != 0 {
		return noStandIn(fmt.Sprintf("#%d was not up to date with main when it was merged", p.Number))
	}
	runs, total, err := listRuns(s.token, s.repo, p.Head.SHA, "", s.b)
	if err != nil {
		return err
	}
	if total != len(runs) {
		return noStandIn(fmt.Sprintf("#%d has %d workflow runs and %d were read", p.Number, total, len(runs)))
	}
	s.head, s.parent = p.Head.SHA, merge.Parents[0].SHA
	s.number, s.tree, s.runs = p.Number, tree, runs
	return nil
}

// split separates the runs the pull request answers for from the others.
func (s *sameTree) split(runs []workflowRun) (rest []workflowRun, lent []lentJob) {
	for _, r := range runs {
		if l, ok := s.cover(r); ok {
			lent = append(lent, l...)
			continue
		}
		rest = append(rest, r)
	}
	return rest, lent
}

// report says which jobs did not run on main and where their answer is.
func (s *sameTree) report(lent []lentJob) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d job(s) did NOT run on main at %s; %s#%d ran them, green, on the same files (tree %s):\n",
		len(lent), short(s.sha), s.repo, s.number, short(s.tree))
	for _, l := range lent {
		fmt.Fprintf(&sb, "  %q %s\n", l.name, l.url)
	}
	return sb.String()
}
