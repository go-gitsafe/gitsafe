package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-gitsafe/gitsafe/ghauth"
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
	for _, args := range [][]string{{"remove"}, {"remove", "--org", "o"}, {"remove", "--id", "5"},
		{"remove", "--org", "x/../../repos/o/r", "--id", "5"}, {"remove", "--org", "o?x=1", "--id", "5"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Fatalf("%v: exit %d, want 2 (%q)", args, code, errb.String())
		}
		if !strings.Contains(errb.String(), "usage: ghrunner remove") {
			t.Fatalf("%v: %q", args, errb.String())
		}
	}
}

func withToken(t *testing.T, tok string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if tok == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(home, ghauth.DefaultFile), []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The subcommand end to end: the token comes from the file, the API is the fake.
func TestRemoveSubcommandReadsTheTokenFileAndRemoves(t *testing.T) {
	withToken(t, "tok")
	f := &fakeOrg{body: runnerJSON("garm-x", "offline", false), delCode: 204}
	srv := httptest.NewServer(f)
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	var out, errb bytes.Buffer
	if code := run([]string{"remove", "--org", "o", "--id", "207", "--name", "garm-x"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
	if f.deletes() != 1 {
		t.Fatalf("requests %v", f.requests)
	}
	// A refusal inside the call is the command's exit status too.
	var out2, err2 bytes.Buffer
	if code := run([]string{"remove", "--org", "o", "--id", "207", "--name", "nope"}, &out2, &err2); code != 1 {
		t.Fatalf("exit %d, want 1: %q", code, err2.String())
	}
}

func TestRemoveSubcommandWithoutATokenFileSendsNothing(t *testing.T) {
	withToken(t, "")
	f := &fakeOrg{body: runnerJSON("garm-x", "offline", false), delCode: 204}
	srv := httptest.NewServer(f)
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	var out, errb bytes.Buffer
	if code := run([]string{"remove", "--org", "o", "--id", "207"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1: %q", code, errb.String())
	}
	if len(f.requests) != 0 {
		t.Fatalf("requests sent without a token: %v", f.requests)
	}
}

func TestRemoveOrgRunnerTransportAndRequestErrors(t *testing.T) {
	var out, errb bytes.Buffer
	// An org the URL parser refuses: no request is built.
	if code := removeOrgRunner("http://x", "tok", "bad\x7forg", 1, "", &out, &errb); code != 1 || !strings.Contains(errb.String(), "nothing was deleted") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
	// A transport that fails on the DELETE only: the GET passed, so the
	// refusal wording must differ and no success is printed.
	f := &fakeOrg{body: runnerJSON("garm-x", "offline", false), delCode: 204}
	srv := httptest.NewServer(f)
	defer srv.Close()
	old := httpDo
	t.Cleanup(func() { httpDo = old })
	httpDo = func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			return nil, errors.New("boom Bearer tok")
		}
		return http.DefaultClient.Do(req)
	}
	out.Reset()
	errb.Reset()
	if code := removeOrgRunner(srv.URL, "tok", "o", 207, "", &out, &errb); code != 1 {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "request failed") || strings.Contains(errb.String(), "boom") || out.Len() != 0 {
		t.Fatalf("stderr %q stdout %q", errb.String(), out.String())
	}
	// A transport that fails on every request: the first read refuses.
	httpDo = func(*http.Request) (*http.Response, error) { return nil, errors.New("down") }
	errb.Reset()
	if code := removeOrgRunner(srv.URL, "tok", "o", 207, "", &out, &errb); code != 1 || !strings.Contains(errb.String(), "nothing was deleted") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
}
