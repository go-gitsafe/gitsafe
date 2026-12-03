package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeOrg serves one runner and records every request. deleted flips on a
// DELETE, after which the runner reads 404 unless stuck is set.
type fakeOrg struct {
	mu       sync.Mutex
	body     string // JSON of the runner, "" means 404
	delCode  int
	stuck    bool
	deleted  bool
	requests []string
}

func (f *fakeOrg) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Path != "/orgs/o/actions/runners/207" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(f.delCode)
		if f.delCode == http.StatusNoContent {
			f.deleted = true
		}
	case http.MethodGet:
		if f.body == "" || (f.deleted && !f.stuck) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, f.body)
	}
}

func (f *fakeOrg) deletes() int {
	n := 0
	for _, r := range f.requests {
		if strings.HasPrefix(r, "DELETE") {
			n++
		}
	}
	return n
}

func runnerJSON(name, status string, busy bool) string {
	return fmt.Sprintf(`{"id":207,"name":%q,"status":%q,"busy":%t}`, name, status, busy)
}

func TestRemoveOrgRunner(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		delCode int
		stuck   bool
		want    string // name argument
		code    int
		deletes int
		err     string
	}{
		{"offline idle runner is removed", runnerJSON("garm-x", "offline", false), 204, false, "", 0, 1, ""},
		{"name matches", runnerJSON("garm-x", "offline", false), 204, false, "garm-x", 0, 1, ""},
		{"name differs", runnerJSON("garm-x", "offline", false), 204, false, "other", 1, 0, "named"},
		{"online", runnerJSON("garm-x", "online", false), 204, false, "", 1, 0, "not offline"},
		{"busy", runnerJSON("garm-x", "offline", true), 204, false, "", 1, 0, "busy"},
		{"missing", "", 204, false, "", 1, 0, "404"},
		{"other id answered", `{"id":9,"name":"n","status":"offline","busy":false}`, 204, false, "", 1, 0, "not that runner"},
		{"garbage", `<html>`, 204, false, "", 1, 0, "not that runner"},
		{"delete refused", runnerJSON("garm-x", "offline", false), 422, false, "", 1, 1, "HTTP 422"},
		{"still there after 204", runnerJSON("garm-x", "offline", false), 204, true, "", 1, 1, "did not give 404"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOrg{body: tc.body, delCode: tc.delCode, stuck: tc.stuck}
			srv := httptest.NewServer(f)
			defer srv.Close()
			var out, errb bytes.Buffer
			code := removeOrgRunner(srv.URL, "tok", "o", 207, tc.want, &out, &errb)
			if code != tc.code {
				t.Fatalf("exit %d, want %d (stderr %q)", code, tc.code, errb.String())
			}
			if n := f.deletes(); n != tc.deletes {
				t.Fatalf("%d DELETE sent, want %d: %v", n, tc.deletes, f.requests)
			}
			if tc.err != "" && !strings.Contains(errb.String(), tc.err) {
				t.Fatalf("stderr %q lacks %q", errb.String(), tc.err)
			}
			if tc.code == 0 && !strings.Contains(out.String(), "removed runner 207") {
				t.Fatalf("stdout %q", out.String())
			}
			if tc.code == 1 && tc.deletes == 0 && !strings.Contains(errb.String(), "nothing was deleted") {
				t.Fatalf("a refusal must say nothing was deleted: %q", errb.String())
			}
		})
	}
}

func TestRemoveOrgRunnerKeepsTheTokenOutOfOutput(t *testing.T) {
	f := &fakeOrg{body: runnerJSON("garm-x", "online", false), delCode: 204}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var out, errb bytes.Buffer
	removeOrgRunner(srv.URL, "tok", "o", 207, "", &out, &errb)
	if strings.Contains(out.String()+errb.String(), "tok") && strings.Contains(out.String()+errb.String(), "Bearer") {
		t.Fatalf("token leaked: %q %q", out.String(), errb.String())
	}
}

func TestRemoveSubcommandUsage(t *testing.T) {
	for _, args := range [][]string{{"remove"}, {"remove", "--org", "o"}, {"remove", "--id", "5"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Fatalf("%v: exit %d, want 2 (%q)", args, code, errb.String())
		}
		if !strings.Contains(errb.String(), "usage: ghrunner remove") {
			t.Fatalf("%v: %q", args, errb.String())
		}
	}
}
