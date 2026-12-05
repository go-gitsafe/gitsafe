package msgfile

import (
	"strings"
	"testing"
	"time"
)

// The first finding is the one reported, and the walk stops at it.
func TestFirstFindingWinsAndWalkStops(t *testing.T) {
	root, _, _, durable, home := world(t)
	a, b := root+"/a.txt", root+"/b.txt"
	got := Check("git commit -F "+a+"; git commit -F "+b, durable, home)
	if !got.Found() || !strings.HasSuffix(got.Path, "/a.txt") {
		t.Errorf("two files: %+v", got)
	}
	got = Check("bash <<<'git commit -F "+a+"' <<<'git commit -F "+b+"'", durable, home)
	if !got.Found() || !strings.HasSuffix(got.Path, "/a.txt") {
		t.Errorf("two here-strings: %+v", got)
	}
	// nothing is visited after the finding.
	var visited int
	old := onStmt
	t.Cleanup(func() { onStmt = old })
	onStmt = func() { visited++ }
	Check("git commit -F "+a+strings.Repeat("; echo x", 50), durable, home)
	if visited > 2 {
		t.Errorf("%d statements visited after the finding", visited)
	}
}

// With no time left even a command that names no file is refused.
func TestStatementDeadline(t *testing.T) {
	_, _, _, durable, home := world(t)
	b := &budget{deadline: time.Now().Add(-time.Second)}
	if got := check("echo hi", durable, home, b, 0); !got.Found() || !strings.Contains(got.Why, "too long") {
		t.Errorf("no time left: %+v", got)
	}
	if Check("echo hi", durable, home).Found() {
		t.Error("with time left: refused")
	}
}

// A resolution that never ends is refused by the resolver's own bound, not by
// the next statement's: one dialect, one statement.
func TestResolveTimeoutRefusesOnItsOwn(t *testing.T) {
	_, _, _, durable, home := world(t)
	oldV, oldR := variants, resolveFn
	t.Cleanup(func() { variants, resolveFn = oldV, oldR })
	variants = variants[:1]
	resolveFn = func(string) string { select {} }
	b := &budget{deadline: time.Now().Add(50 * time.Millisecond)}
	got := check("git commit -F "+durable+"/.git/m.txt", durable, home, b, 0)
	if !got.Found() || !strings.Contains(got.Why, "path took too long") {
		t.Errorf("%+v", got)
	}
}

// A wrapper with nothing after it runs nothing.
func TestWrapperAloneIsAllowed(t *testing.T) {
	_, _, _, durable, home := world(t)
	for _, c := range []string{"env", "nohup", "command", "env -i", "time", "exec"} {
		if Check(c, durable, home).Found() {
			t.Errorf("%q refused", c)
		}
	}
}

// The no-escape fast paths cost nothing: no copy is made.
func TestSpellingFastPathsDoNotAllocate(t *testing.T) {
	s := strings.Repeat("a", 64)
	b := strings.Repeat(`a\b`, 20)
	var sink string
	for name, f := range map[string]func(){
		"unescape plain": func() { sink = unescape(s, false, false) },
		"unescape raw":   func() { sink = unescape(b, false, true) },
		"ansiC plain":    func() { sink = ansiC(s) },
	} {
		if n := testing.AllocsPerRun(50, f); n != 0 {
			t.Errorf("%s allocates %v times", name, n)
		}
	}
	_ = sink
	if got := unescape(b, false, true); got != b {
		t.Error("raw text was changed")
	}
}
