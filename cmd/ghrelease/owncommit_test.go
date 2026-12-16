package main

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func noSleep(t *testing.T) {
	t.Helper()
	o := sleep
	sleep = func(time.Duration) {}
	t.Cleanup(func() { sleep = o })
}

func posted(s *stub, what string) bool {
	for _, c := range s.calls {
		if c == "POST /repos/o/r/"+what {
			return true
		}
	}
	return false
}

// The 2026-11-29 incident: pulls/3 names the merge commit of ANOTHER pull
// request (merged just before by a peer). Nothing may be tagged.
func TestAMergeCommitOfAnotherPullRequestIsNotTagged(t *testing.T) {
	noSleep(t)
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3":                reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"b95a5920"}`),
		"GET /repos/o/r/commits/b95a5920/pulls": reply(http.StatusOK, `[{"number":5}]`),
		"GET /repos/o/r/commits/b95a5920":       reply(http.StatusOK, `{"commit":{"message":"other thing (#5)"}}`),
		"POST /repos/o/r/git/refs":              reply(http.StatusCreated, `{}`),
		"POST /repos/o/r/releases":              reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1; stdout %q", code, out.String())
	}
	if posted(s, "git/refs") || posted(s, "releases") {
		t.Errorf("it tagged or released a commit that is not the pull request's: %v", s.calls)
	}
	for _, want := range []string{"b95a592", "not to it", "nothing was tagged"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr %q lacks %q", errb.String(), want)
		}
	}
}

// A stale read is re-read: the second answer is the right commit.
func TestAStaleMergeCommitIsReadAgain(t *testing.T) {
	noSleep(t)
	reads := 0
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/commits/b95a5920/pulls": reply(http.StatusOK, `[{"number":5}]`),
		"GET /repos/o/r/commits/b95a5920":       reply(http.StatusOK, `{"commit":{"message":"other (#5)"}}`),
		"POST /repos/o/r/git/refs":              reply(http.StatusCreated, `{}`),
		"POST /repos/o/r/releases":              reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	inner := httpDo
	httpDo = func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/pulls/3" {
			reads++
			if reads <= 2 { // the dry state read and the first post-merge read
				return reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"b95a5920"}`), nil
			}
			return reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000"}`), nil
		}
		return inner(r)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "tagged v1.0.0 at cafebab") {
		t.Errorf("stdout %q", out.String())
	}
}

func TestNamesPull(t *testing.T) {
	for _, c := range []struct {
		msg  string
		n    int
		want bool
	}{
		{"fix it (#500)", 500, true},
		{"fix it (#500)\n\nbody (#7)", 7, false},
		{"fix it (#5000)", 500, false},
		{"Merge pull request #12 from a/b", 12, true},
		{"Merge pull request #123 from a/b", 12, false},
		{"plain", 1, false},
	} {
		if got := namesPull(c.msg, c.n); got != c.want {
			t.Errorf("namesPull(%q, %d) = %v", c.msg, c.n, got)
		}
	}
}

// A commit GitHub does not associate with the PR but whose message names it
// (a lagging commits/pulls index) is still its own.
func TestACommitNamedByItsMessageIsOwn(t *testing.T) {
	noSleep(t)
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3":                    reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000"}`),
		"GET /repos/o/r/commits/cafebabe0000/pulls": reply(http.StatusOK, `[]`),
		"GET /repos/o/r/commits/cafebabe0000":       reply(http.StatusOK, `{"commit":{"message":"mine (#3)"}}`),
		"POST /repos/o/r/git/refs":                  reply(http.StatusCreated, `{}`),
		"POST /repos/o/r/releases":                  reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

// An unreadable verification refuses: it is not a pass.
func TestAnUnverifiableMergeCommitIsNotTagged(t *testing.T) {
	noSleep(t)
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3":                    reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000"}`),
		"GET /repos/o/r/commits/cafebabe0000/pulls": reply(http.StatusForbidden, `{}`),
		"POST /repos/o/r/git/refs":                  reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if posted(s, "git/refs") || !strings.Contains(errb.String(), "could not verify") {
		t.Errorf("calls %v stderr %q", s.calls, errb.String())
	}
}

// Every way the verification itself can fail refuses, and each is held by its
// own case: the pull request names a commit and the answer about it is bad.
func TestEveryUnreadableVerificationRefuses(t *testing.T) {
	const pulls = "GET /repos/o/r/commits/cafebabe0000/pulls"
	const commit = "GET /repos/o/r/commits/cafebabe0000"
	for _, c := range []struct {
		name   string
		routes map[string]*http.Response
		fail   string // a path whose transport fails
	}{
		{"transport error on the pulls", nil, pulls},
		{"refused pulls", map[string]*http.Response{pulls: reply(http.StatusForbidden, `[{"number":3}]`)}, ""},
		// The message names the pull request, so only the decode failure refuses.
		{"undecodable pulls", map[string]*http.Response{pulls: reply(http.StatusOK, `not json`), commit: reply(http.StatusOK, `{"commit":{"message":"mine (#3)"}}`)}, ""},
		{"transport error on the commit", map[string]*http.Response{pulls: reply(http.StatusOK, `[{"number":3}]`)}, commit},
		{"refused commit", map[string]*http.Response{pulls: reply(http.StatusOK, `[{"number":3}]`), commit: reply(http.StatusInternalServerError, `{"commit":{"message":"x"}}`)}, ""},
		{"undecodable commit", map[string]*http.Response{pulls: reply(http.StatusOK, `[{"number":3}]`), commit: reply(http.StatusOK, `not json`)}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			noSleep(t)
			by := map[string]*http.Response{
				"GET /repos/o/r/pulls/3":   reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000"}`),
				"POST /repos/o/r/git/refs": reply(http.StatusCreated, `{}`),
				"POST /repos/o/r/releases": reply(http.StatusCreated, `{}`),
			}
			for k, v := range c.routes {
				by[k] = v
			}
			s := &stub{byPath: by}
			install(t, s)
			inner := httpDo
			httpDo = func(r *http.Request) (*http.Response, error) {
				if c.fail != "" && r.Method+" "+r.URL.Path == c.fail {
					return nil, errors.New("connection reset")
				}
				return inner(r)
			}
			var out, errb bytes.Buffer
			if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 1 {
				t.Fatalf("exit %d, want 1; stdout %q", code, out.String())
			}
			if posted(s, "git/refs") {
				t.Errorf("it tagged: %v", s.calls)
			}
		})
	}
}

// The first verified read is the last: no second read, no wait.
func TestOwnCommitStopsAtTheFirstVerifiedRead(t *testing.T) {
	slept := 0
	o := sleep
	sleep = func(time.Duration) { slept++ }
	t.Cleanup(func() { sleep = o })
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3": reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000","base":{"ref":"main"}}`),
	}}
	install(t, s)
	sha, base, err := ownCommit("t", "o/r", 3)
	if err != nil || sha != "cafebabe0000" || base != "main" {
		t.Fatalf("ownCommit = %q %q %v", sha, base, err)
	}
	reads := 0
	for _, c := range s.calls {
		if c == "GET /repos/o/r/pulls/3" {
			reads++
		}
	}
	if reads != 1 || slept != 0 {
		t.Errorf("%d read(s), %d wait(s); want 1 and 0", reads, slept)
	}
}

// ⛔ 2026-12-16: ghmerge merged cloud-pool-managers/garm-provider-openstack#29,
// and the read right after said merged:false; ~30 s later it said merged:true.
// The read is eventually consistent, so "not merged" is re-read, not believed.
func TestAMergeNotYetVisibleIsReadAgainAndTagged(t *testing.T) {
	noSleep(t)
	reads := 0
	s := &stub{byPath: map[string]*http.Response{
		"POST /repos/o/r/git/refs": reply(http.StatusCreated, `{}`),
		"POST /repos/o/r/releases": reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	inner := httpDo
	httpDo = func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/pulls/3" {
			reads++
			if reads <= 2 { // the state read before the merge, then the first one after it
				return reply(http.StatusOK, `{"merged":false}`), nil
			}
			return reply(http.StatusOK, `{"merged":true,"merge_commit_sha":"cafebabe0000","base":{"ref":"main"}}`), nil
		}
		return inner(r)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "tagged v1.0.0 at cafebab") {
		t.Errorf("stdout %q", out.String())
	}
}

// Fail closed: if every read still says not merged, nothing is tagged, the
// reads are bounded, the whole wait is capped, and the message says a rerun
// resumes.
func TestAMergeNeverVisibleIsBoundedAndNotTagged(t *testing.T) {
	var waited time.Duration
	o := sleep
	sleep = func(d time.Duration) { waited += d }
	t.Cleanup(func() { sleep = o })
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3":   reply(http.StatusOK, `{"merged":false}`),
		"POST /repos/o/r/git/refs": reply(http.StatusCreated, `{}`),
		"POST /repos/o/r/releases": reply(http.StatusCreated, `{}`),
	}}
	install(t, s)
	sleep = func(d time.Duration) { waited += d }
	var out, errb bytes.Buffer
	if code := run([]string{"-token-file", withToken(t, "t"), "--no-review", "the test is not about review", "o/r", "3", "v1.0.0"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if posted(s, "git/refs") || posted(s, "releases") {
		t.Errorf("it tagged: %v", s.calls)
	}
	if waited > 15*time.Second || waited < 5*time.Second {
		t.Errorf("waited %v in total, want between 5 s and 15 s", waited)
	}
	for _, want := range []string{"not merged", "nothing was tagged", "rerun the same ghrelease command"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr %q lacks %q", errb.String(), want)
		}
	}
	if strings.Contains(errb.String(), "by hand") {
		t.Errorf("stderr %q still says by hand", errb.String())
	}
}

// ownCommit alone: a pull request that never reads as merged is an error after
// ownCommitReads reads.
func TestOwnCommitOfAnUnmergedPullRequestIsAnErrorAfterBoundedReads(t *testing.T) {
	noSleep(t)
	s := &stub{byPath: map[string]*http.Response{
		"GET /repos/o/r/pulls/3": reply(http.StatusOK, `{"merged":false}`),
	}}
	install(t, s)
	if _, _, err := ownCommit("t", "o/r", 3); err == nil || !strings.Contains(err.Error(), "not merged") {
		t.Errorf("err = %v", err)
	}
	reads := 0
	for _, c := range s.calls {
		if c == "GET /repos/o/r/pulls/3" {
			reads++
		}
	}
	if reads != ownCommitReads {
		t.Errorf("%d reads, want %d", reads, ownCommitReads)
	}
}
