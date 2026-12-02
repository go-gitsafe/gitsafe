package main

// The review gate (go-fleettools/fleettools#398) as ghrelease applies it: the
// rules are package reviewgate's, tested there; these tests are about what this
// command does with them.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// The ghmerge on PATH is not what a test asks about: unless a test says
// otherwise it is a current one, which has the review gate.
func init() {
	ghmergeHelp = func() (string, error) { return currentHelp, nil }
}

const (
	currentHelp = "Usage: ghmerge [flags]\n      --waive stringArray   waive this check\n" +
		"      --issues-waiver string\n      --review string\n      --no-review string\n"
	reviewHead = "0123456789abcdef0123456789abcdef01234567"
	reviewLink = "https://github.com/o/r/pull/3#pullrequestreview-11"
)

// reviewGitHub is a GitHub on which pull request 3 is already merged and holds
// one review.
type reviewGitHub struct {
	mu                 sync.Mutex
	reviewer, body     string
	reviewCode         int // 0: 200
	headCode           int // 0: 200
	notes              []string
	comments           []string // bodies posted on the pull request
	commentCode        int      // 0: 201
	releaseCode        int      // 0: 201
	tagged, releaseReq bool
	asked              []string
	agents             map[string]string // issue comment id -> body of a per-agent verdict
}

func (g *reviewGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("X-RateLimit-Remaining", "4000")
	g.asked = append(g.asked, r.Method+" "+r.URL.Path)
	switch r.Method + " " + r.URL.Path {
	case "GET /repos/o/r/git/matching-refs/tags/v":
		fmt.Fprint(w, `[]`)
	case "GET /repos/o/r/git/ref/tags/v1.0.0":
		http.NotFound(w, r)
	case "GET /repos/o/r/pulls/3":
		if g.headCode != 0 {
			w.WriteHeader(g.headCode)
			return
		}
		fmt.Fprintf(w, `{"merged":true,"merge_commit_sha":%q,"base":{"ref":"main"},"head":{"sha":%q},"user":{"login":"dave"}}`, mergeSHA, reviewHead)
	case "GET /repos/o/r/commits/" + reviewHead:
		fmt.Fprint(w, `{"author":{"login":"alice"},"committer":{"login":"alice"}}`)
	case "GET /repos/o/r/pulls/3/commits":
		fmt.Fprint(w, `[{"author":{"login":"alice"},"committer":{"login":"alice"}}]`)
	case "GET /repos/o/r/pulls/3/reviews/11":
		if g.reviewCode != 0 {
			w.WriteHeader(g.reviewCode)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]any{"login": g.reviewer}, "body": g.body, "state": "COMMENTED"})
	case "GET /repos/o/r/commits/" + mergeSHA + "/pulls":
		fmt.Fprint(w, `[{"number":3}]`)
	case "GET /repos/o/r/commits/" + mergeSHA:
		fmt.Fprint(w, `{"commit":{"message":"x"}}`)
	case "GET /repos/o/r/actions/runs":
		fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[%s]}`, run1("ci", "completed", "success"))
	case "POST /repos/o/r/git/refs":
		g.tagged = true
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
	case "POST /repos/o/r/releases":
		b, _ := io.ReadAll(r.Body)
		var in map[string]any
		_ = json.Unmarshal(b, &in)
		s, _ := in["body"].(string)
		g.notes = append(g.notes, s)
		g.releaseReq = in["generate_release_notes"] == true
		if g.releaseCode != 0 {
			w.WriteHeader(g.releaseCode)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
	case "POST /repos/o/r/issues/3/comments":
		b, _ := io.ReadAll(r.Body)
		var in map[string]string
		_ = json.Unmarshal(b, &in)
		g.comments = append(g.comments, in["body"])
		if g.commentCode != 0 {
			w.WriteHeader(g.commentCode)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{}`)
	default:
		if id, ok := strings.CutPrefix(r.URL.Path, "/repos/o/r/issues/comments/"); ok && g.agents[id] != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"issue_url": "https://api.github.com/repos/o/r/issues/3",
				"user": map[string]any{"login": g.reviewer}, "body": g.agents[id]})
			return
		}
		http.NotFound(w, r)
	}
}

// Linked per-agent verdicts: the release stamp, in the notes and on the pull
// request, says reviewed by N agents and never WITHOUT independent review.
func TestPerAgentVerdictsAreStampedAsAgentsOnARelease(t *testing.T) {
	pr := "https://github.com/o/r/pull/3"
	g := &reviewGitHub{reviewer: "alice",
		body: "Verdict: SOUND\n" + reviewHead + "\n" + pr + "#issuecomment-21\n" + pr + "#issuecomment-22\nReviewed-by: 2 agents, m",
		agents: map[string]string{
			"21": reviewHead + "\nReviewer-agent: a1 (m)\nVerdict: MERGE-OK",
			"22": reviewHead + "\nReviewer-agent: a2 (m)\nVerdict: SOUND",
		}}
	code, _, errs := reviewScenario(t, g, nil, "--review", reviewLink)
	if code != 0 || !g.tagged || len(g.notes) != 1 || len(g.comments) != 1 {
		t.Fatalf("exit %d tagged %v notes %q comments %q: %s", code, g.tagged, g.notes, g.comments, errs)
	}
	want := "Tagged after review: the review " + reviewLink + " is reviewed by 2 independent adversarial AI agents (` m `): verdicts " +
		pr + "#issuecomment-21 " + pr + "#issuecomment-22, each bound to 0123456; all comments posted from the same GitHub account (alice), " +
		"so agent independence is attested by the per-agent comments, not proven by identity (merge of o/r#3)"
	for _, s := range []string{g.notes[0], g.comments[0]} {
		if s != want {
			t.Errorf("stamp %q", s)
		}
	}
}

// reviewScenario runs `ghrelease [args] o/r 3 v1.0.0`, with the merge stubbed by
// merge when it is not nil.
func reviewScenario(t *testing.T, g *reviewGitHub, merge func(flags []string) error, args ...string) (code int, out, errs string) {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	clk := &fakeClock{}
	oh, om, osl, on := httpDo, runMerge, sleep, now
	t.Cleanup(func() { httpDo, runMerge, sleep, now = oh, om, osl, on })
	httpDo = func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultClient.Do(req)
	}
	runMerge = func(_ string, _ int, flags []string, _, _ io.Writer) error {
		if merge == nil {
			t.Error("ghmerge was run on a pull request that is already merged")
			return nil
		}
		return merge(flags)
	}
	sleep, now = clk.sleep, clk.now
	var o, e bytes.Buffer
	full := append([]string{"-token-file", withToken(t, "t"), "-no-backfill"}, args...)
	full = append(full, "o/r", "3", "v1.0.0")
	code = run(full, &o, &e)
	return code, o.String(), e.String()
}

func TestAMergedPullRequestWithAGoodReviewIsTagged(t *testing.T) {
	g := &reviewGitHub{reviewer: "bob", body: "Verdict: SOUND\n" + reviewHead}
	code, out, errs := reviewScenario(t, g, nil, "--review", reviewLink)
	if code != 0 || !g.tagged || !strings.Contains(out, "by bob, not the head author alice") {
		t.Fatalf("exit %d tagged %v\n%s%s", code, g.tagged, out, errs)
	}
	if !g.releaseReq || g.notes[0] != "" || len(g.comments) != 0 {
		t.Errorf("a reviewed release carries no stamp: %q %q", g.notes, g.comments)
	}
}

// The reviewer is the head author's own account (an AI reviewer under it): the
// release is stamped WITHOUT independent review, in the notes AND on the pull
// request, and it is never a silent pass.
func TestASelfAttestedReviewIsStampedWithoutIndependence(t *testing.T) {
	g := &reviewGitHub{reviewer: "alice", body: "Verdict: SOUND\n" + reviewHead + "\nReviewed-by: 1 agent, claude-opus-4"}
	code, _, errs := reviewScenario(t, g, nil, "--review", reviewLink)
	if code != 0 || !g.tagged || len(g.notes) != 1 || len(g.comments) != 1 {
		t.Fatalf("exit %d tagged %v notes %q comments %q: %s", code, g.tagged, g.notes, g.comments, errs)
	}
	for _, s := range []string{g.notes[0], g.comments[0]} {
		if !strings.HasPrefix(s, "Tagged WITHOUT independent review") || !strings.HasSuffix(s, "(merge of o/r#3)") {
			t.Errorf("stamp %q", s)
		}
	}
}

// A waiver is on the pull request too, so -release-only, which republishes with no
// stamp, cannot lose it when the release call failed.
func TestTheWaiverSurvivesAFailedRelease(t *testing.T) {
	g := &reviewGitHub{releaseCode: http.StatusUnprocessableEntity}
	code, _, _ := reviewScenario(t, g, nil, "--no-review", "docs only")
	if code != 1 || !g.tagged || len(g.comments) != 1 ||
		g.comments[0] != "Tagged WITHOUT review evidence (--no-review): ` docs only ` (merge of o/r#3)" {
		t.Errorf("exit %d tagged %v comments %q", code, g.tagged, g.comments)
	}
}

func TestAWaiverThatCannotBeStampedTagsNothing(t *testing.T) {
	g := &reviewGitHub{commentCode: http.StatusForbidden}
	code, _, errs := reviewScenario(t, g, nil, "--no-review", "docs only")
	if code != 1 || g.tagged || !strings.Contains(errs, "could not be posted") || !strings.Contains(errs, "nothing was tagged") {
		t.Errorf("exit %d tagged %v: %s", code, g.tagged, errs)
	}
}

func TestAMergedPullRequestWithABadReviewIsNotTagged(t *testing.T) {
	g := &reviewGitHub{reviewer: "bob", body: reviewHead + "\nVerdict: BLOCK"}
	code, _, errs := reviewScenario(t, g, nil, "--review", reviewLink)
	if code != 1 || g.tagged || !strings.Contains(errs, "its verdict is BLOCK") || !strings.Contains(errs, "nothing was tagged") {
		t.Errorf("exit %d tagged %v: %s", code, g.tagged, errs)
	}
}

func TestAnUnreadableReviewIsStatusFiveAndNothingIsTagged(t *testing.T) {
	g := &reviewGitHub{reviewCode: http.StatusInternalServerError}
	code, _, errs := reviewScenario(t, g, nil, "--review", reviewLink)
	if code != 5 || g.tagged || !strings.Contains(errs, "UNREAD") {
		t.Errorf("exit %d tagged %v: %s", code, g.tagged, errs)
	}
}

func TestAnUnreadableHeadIsStatusFive(t *testing.T) {
	// mergeState reads the same pull request first, so only the second read fails
	g := &reviewGitHub{reviewer: "bob", body: "Verdict: SOUND\n" + reviewHead}
	var n int
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r/pulls/3" {
			n++
			if n == 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		g.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	oh := httpDo
	defer func() { httpDo = oh }()
	httpDo = func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme, req.URL.Host = target.Scheme, target.Host
		return http.DefaultClient.Do(req)
	}
	var o, e bytes.Buffer
	code := run([]string{"-token-file", withToken(t, "t"), "-no-backfill", "--review", reviewLink, "o/r", "3", "v1.0.0"}, &o, &e)
	if code != 5 || g.tagged || !strings.Contains(e.String(), "UNREAD: the pull request's head") {
		t.Errorf("exit %d tagged %v (pulls read %d): %s", code, g.tagged, n, e.String())
	}
}

func TestTheWaiverIsStampedInTheReleaseNotes(t *testing.T) {
	g := &reviewGitHub{}
	code, _, errs := reviewScenario(t, g, nil, "--no-review", "docs only,\n a typo")
	if code != 0 || !g.tagged || len(g.notes) != 1 {
		t.Fatalf("exit %d tagged %v: %s", code, g.tagged, errs)
	}
	if want := "Tagged WITHOUT review evidence (--no-review): ` docs only, a typo ` (merge of o/r#3)"; g.notes[0] != want || !g.releaseReq {
		t.Errorf("notes %q (generated %v), want %q beside the generated notes", g.notes[0], g.releaseReq, want)
	}
}

func TestTheWaiverOpensTheCallersNotes(t *testing.T) {
	g := &reviewGitHub{}
	notes := t.TempDir() + "/notes.md"
	if err := os.WriteFile(notes, []byte("hand written"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errs := reviewScenario(t, g, nil, "--no-review", "why", "--notes-file", notes)
	if code != 0 || len(g.notes) != 1 || !strings.HasPrefix(g.notes[0], "Tagged WITHOUT review evidence (--no-review): ` why `") ||
		!strings.HasSuffix(g.notes[0], "\n\nhand written") || g.releaseReq {
		t.Errorf("exit %d notes %q: %s", code, g.notes, errs)
	}
}

func TestNeitherFlagRefusesBeforeAnyRequest(t *testing.T) {
	g := &reviewGitHub{}
	code, _, errs := reviewScenario(t, g, nil)
	if code != 1 || len(g.asked) != 0 || !strings.Contains(errs, "fails closed") {
		t.Errorf("exit %d asked %q: %s", code, g.asked, errs)
	}
}

func TestADryRunNeedsNoReviewFlag(t *testing.T) {
	g := &reviewGitHub{}
	if code, _, errs := reviewScenario(t, g, nil, "--dry-run"); code != 0 {
		t.Errorf("exit %d: %s", code, errs)
	}
}

func TestMisuseOfTheReviewFlagsIsStatusTwo(t *testing.T) {
	for name, args := range map[string][]string{
		"both":         {"--review", reviewLink, "--no-review", "why"},
		"empty waiver": {"--no-review", " "},
		"empty review": {"--review", " "},
	} {
		g := &reviewGitHub{}
		if code, _, _ := reviewScenario(t, g, nil, args...); code != 2 || len(g.asked) != 0 {
			t.Errorf("%s: exit %d asked %q", name, code, g.asked)
		}
	}
}

func TestAnOlderGhmergeIsRefusedBeforeItMerges(t *testing.T) {
	for _, err := range []error{nil, errors.New("not found")} {
		g := newWaiveMain()
		g.help, g.helpErr = "Usage: ghmerge\n      --waive\n", err
		code, _, errs := waiveScenario(t, g)
		if code != 1 || g.ran != 0 || g.tagged() || !strings.Contains(errs, "no review gate") {
			t.Errorf("err %v: exit %d ran %d: %s", err, code, g.ran, errs)
		}
	}
}

// testWhy is the waiver the older tests pass: they are about something else.
const testWhy = "the test is not about review"

// reviewFlags is the review flag a scenario adds when its args bring none.
func reviewFlags(args []string) []string {
	for _, a := range args {
		if a == "--review" {
			return nil
		}
	}
	return []string{"--no-review", testWhy}
}

func TestTheReviewFlagsReachGhmerge(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{"--review " + reviewLink, "--review " + reviewLink},
		{"--no-review why", "--no-review why"},
	} {
		g := newWaiveMain()
		g.script = [][]string{{run1("ci", "completed", "success")}}
		code, _, errs := waiveScenario(t, g, strings.Fields(c.args)...)
		if code != 0 || strings.Join(g.mergeFlags, " ") != c.want {
			t.Errorf("%s: exit %d flags %q: %s", c.args, code, g.mergeFlags, errs)
		}
	}
}

func TestGhmergeStatusFiveIsStatusFive(t *testing.T) {
	g := newWaiveMain()
	g.mergeErr = errReviewUnread
	code, _, errs := waiveScenario(t, g, "--review", reviewLink)
	if code != 5 || g.tagged() || !strings.Contains(errs, "UNREAD") {
		t.Errorf("exit %d: %s", code, errs)
	}
}

func TestExecMergeMapsStatusFive(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/ghmerge", []byte("#!/bin/sh\nexit 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if err := execMerge("o/r", 3, nil, io.Discard, io.Discard); !errors.Is(err, errReviewUnread) {
		t.Errorf("err = %v", err)
	}
}

func TestTheReviewFlagsAreDocumented(t *testing.T) {
	var out bytes.Buffer
	c := RootCmd()
	c.SetOut(&out)
	c.SetArgs([]string{"--help"})
	_ = c.Execute()
	for _, w := range []string{"--review", "--no-review", "Reviewed-by", "ATTESTATION, not proof of identity", "40-character", "status 5"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("--help lacks %q", w)
		}
	}
}

// A comment that cannot even be sent is an error, never a silent success: the
// waiver stamp must be on the pull request before a tag.
func TestCommentPRReportsATransportFailure(t *testing.T) {
	was := httpDo
	httpDo = func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }
	t.Cleanup(func() { httpDo = was })
	if err := commentPR("t", "o/r", 3, "stamp"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %v", err)
	}
}
