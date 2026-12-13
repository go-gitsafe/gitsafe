package cloneroot

import (
	"fmt"
	"strings"
	"testing"
)

func newChecker(cwd string) *checker {
	return &checker{home: home, root: root, rsegs: strings.Split(strings.TrimPrefix(root, "/"), "/"), vars: map[string]string{}, cwd: cwd}
}

// An unknown working directory places nothing that is relative to it: the
// word is "cannot place", never a relative path that happens to look fine.
func TestResolveWithNoCwdPlacesNothingRelative(t *testing.T) {
	c := newChecker("")
	for _, tok := range []string{"go-x", "~+/go-x", "$PWD/go-x", "$UNKNOWN/go-x", "$HOME.x/go-x"} {
		if abs, ok := c.resolve(tok); ok {
			t.Errorf("resolve(%q) with no cwd = %q, true; want not placed", tok, abs)
		}
	}
	if abs, ok := c.resolve("$HOME/x"); !ok || abs != home+"/x" {
		t.Errorf("resolve($HOME/x) = %q, %v", abs, ok)
	}
	c = newChecker(root)
	for tok, want := range map[string]string{
		"go-x":           root + "/go-x",
		"~+/go-x":        root + "/go-x",
		"$PWD/go-x":      root + "/go-x",
		"$UNKNOWN/go-x":  root + "/$UNKNOWN/go-x",
		"$HOME.x/go-x":   root + "/$HOME.x/go-x",
		"${HOME}.x/go-x": root + "/${HOME}.x/go-x",
	} {
		if abs, ok := c.resolve(tok); !ok || abs != want {
			t.Errorf("resolve(%q) = %q, %v; want %q", tok, abs, ok, want)
		}
	}
}

// A remembered variable holds an absolute path, and at most maxVars of them.
func TestAssignRemembersPathsAndIsBounded(t *testing.T) {
	c := newChecker(root)
	c.assign("REL", "go-x")
	c.assign("EMPTY", "")
	c.assign("ABS", "/var/log")
	if _, ok := c.vars["REL"]; ok {
		t.Error("a relative value was remembered")
	}
	if _, ok := c.vars["EMPTY"]; ok {
		t.Error("an empty value was remembered")
	}
	if c.vars["ABS"] != "/var/log" {
		t.Errorf("ABS = %q", c.vars["ABS"])
	}
	for i := 0; i < 3*maxVars; i++ {
		c.assign(fmt.Sprintf("V%d", i), "/var/log")
	}
	if len(c.vars) != maxVars {
		t.Errorf("remembered %d variables, want exactly %d", len(c.vars), maxVars)
	}
}
