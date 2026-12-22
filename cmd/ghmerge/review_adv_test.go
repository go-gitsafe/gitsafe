package main

// Adversarial review of #202. Each test asserts what a SOUND gate would do;
// a failure is a finding.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const advNewHead = "fedcba9876543210fedcba9876543210fedcba98"

// The head moves after the review was judged: the first read of the pull
// request says head A (reviewed) with mergeable null; the re-read in the
// mergeable loop says head B (never reviewed). The merge must not happen, or
// at least the PUT must carry sha=A so GitHub refuses it.
func TestAdvHeadMovesBetweenReviewAndMerge(t *testing.T) {
	was := mergeableWait
	mergeableWait = time.Millisecond
	t.Cleanup(func() { mergeableWait = was })
	reads, merged, mergeBody := 0, false, ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/repos/"+reviewRepo)
		switch {
		case isStackedList(r):
			fmt.Fprint(w, "[]")
		case p == "/pulls/1":
			reads++
			pr := green()
			if reads == 1 {
				pr["mergeable"] = nil
				pr["mergeable_state"] = "unknown"
				pr["head"].(map[string]any)["sha"] = reviewHead
			} else {
				pr["head"].(map[string]any)["sha"] = advNewHead
			}
			_ = json.NewEncoder(w).Encode(pr)
		case strings.HasPrefix(p, "/commits/") && !strings.HasSuffix(p, "/check-runs") && !strings.HasSuffix(p, "/status"):
			fmt.Fprint(w, `{"author":{"login":"alice"}}`)
		case p == "/pulls/1/reviews/11":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user": map[string]any{"login": "bob"}, "body": "head " + reviewHead + "\nVerdict: SOUND", "state": "COMMENTED"})
		case strings.HasSuffix(p, "/commits"):
			fmt.Fprint(w, `[{"commit":{"message":"a commit"}}]`)
		case strings.HasSuffix(p, "/merge"):
			b, _ := io.ReadAll(r.Body)
			mergeBody = string(b)
			merged = true
			fmt.Fprint(w, `{"merged":true}`)
		case strings.Contains(p, "/check-runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{"check_runs": []map[string]any{green2()}})
		case strings.HasSuffix(p, "/status"):
			fmt.Fprint(w, `{"statuses":[]}`)
		case strings.Contains(p, "/git/refs/heads/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.Close)
	wasAPI := apiBase
	apiBase = s.URL
	t.Cleanup(func() { apiBase = wasAPI })
	var out, errb strings.Builder
	code := run([]string{"-token-file", withToken(t), "--review", reviewURL, reviewRepo, "1"}, &out, &errb)
	if merged {
		t.Errorf("merged head %s on a review of %s (exit %d); PUT body %s — not bound to the reviewed SHA", advNewHead[:7], reviewHead[:7], code, mergeBody)
	}
	if merged && !strings.Contains(mergeBody, reviewHead) {
		t.Errorf("the merge PUT carries no expected head sha: %s", mergeBody)
	}
}
