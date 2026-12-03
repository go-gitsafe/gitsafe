package main

import (
	"strings"
	"testing"
)

func TestNoVerifyIsRefusedAndOtherFlagsAreNot(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"--no-verify", "origin", "main"}, true},
		{[]string{"origin", "main", "--no-verify"}, true},
		{[]string{"-u", "origin", "main"}, false},
		{[]string{"--verify", "origin"}, false},
		{[]string{"--", "--no-verify"}, false},
		{nil, false},
	} {
		if got := noVerify(c.args); got != c.want {
			t.Errorf("noVerify(%v) = %v, want %v", c.args, got, c.want)
		}
	}
}

func fakeHooks(t *testing.T, vals map[string]string) {
	t.Helper()
	old := hooksPathReader
	hooksPathReader = func(scope string) (string, bool) { v, ok := vals[scope]; return v, ok }
	t.Cleanup(func() { hooksPathReader = old })
}

func TestHooksPathProblem(t *testing.T) {
	const g = "/home/u/.config/git/hooks"
	for _, c := range []struct {
		name string
		vals map[string]string
		bad  string // "" = accepted, else a word of the reason
	}{
		{"global guarded", map[string]string{"global": g, "": g}, ""},
		{"trailing slash", map[string]string{"global": g + "/", "": g + "/"}, ""},
		{"global elsewhere", map[string]string{"global": "/tmp/h", "": "/tmp/h"}, "global"},
		{"per-repo override", map[string]string{"global": g, "local": ".githooks", "": ".githooks"}, "local"},
		{"per-repo same dir", map[string]string{"global": g, "local": g, "": g}, ""},
		{"unset everywhere", map[string]string{}, "not set"},
		{"effective differs only", map[string]string{"global": g, "": "/x"}, "not"},
	} {
		fakeHooks(t, c.vals)
		got := hooksPathProblem(g)
		if (c.bad == "") != (got == "") || (c.bad != "" && !strings.Contains(got, c.bad)) {
			t.Errorf("%s: problem %q, want %q", c.name, got, c.bad)
		}
	}
	if hooksPathProblem("") == "" {
		t.Error("an unknown guarded dir was accepted")
	}
}
