package main

import (
	"net/http"
	"strings"
	"testing"
)

// GitHub answers 409 when the sha sent with the merge is not the head.
func TestAdv2ShaMismatchIsARefusal(t *testing.T) {
	for _, st := range []int{http.StatusConflict, http.StatusUnprocessableEntity} {
		f := &reviewFake{reviewer: "bob", body: "head " + reviewHead + "\nVerdict: SOUND", mergeStatus: st}
		code, _, errb := reviewRun(t, f, "--review", reviewURL)
		if code == 0 || f.merged {
			t.Errorf("status %d: code %d merged %v", st, code, f.merged)
		}
		if n := strings.Count(strings.Join(f.requests, "\n"), "/merge"); n != 1 {
			t.Errorf("status %d: %d merge requests (retried): %s", st, n, errb)
		}
	}
}
