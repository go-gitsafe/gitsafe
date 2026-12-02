package sumdb

import (
	"strings"
	"testing"

	"golang.org/x/mod/module"
)

// Round 2 N1: the reason an inherited opt-out is stamped with reaches PUBLIC
// release notes, so it names the variables and the ONE glob that matched, on one
// line, never the operator's whole list.
func TestPreflightMessageNamesOnlyTheMatchingGlob(t *testing.T) {
	val := "github.com/o,git.internal.example/secret-team\n\n# heading <!-- x -->,other.private.example"
	rig(t, config{sumdb: "sum.golang.org", nosumdb: val})
	r := Preflight(rigCtx, []module.Version{{Path: "github.com/o/r", Version: "v1.0.0"}})
	if r.Status != StatusNotPublic {
		t.Fatalf("status %s", r.Status)
	}
	for _, leak := range []string{"internal.example", "other.private", "heading"} {
		if strings.Contains(r.Message, leak) {
			t.Errorf("message publishes %q: %q", leak, r.Message)
		}
	}
	if !strings.Contains(r.Message, "GONOSUMDB/GOPRIVATE") || !strings.Contains(r.Message, "github.com/o") {
		t.Errorf("message names neither the variables nor the matching glob: %q", r.Message)
	}
	stamp, err := Stamp("Released", "inherited environment, not --no-sumdb", r.Message)
	if err != nil || strings.ContainsAny(stamp, "\n\r") {
		t.Errorf("stamp %q err %v: not one line", stamp, err)
	}
}

// A matching glob is bounded and folded by excerpt, even when it is hostile.
func TestMatchingGlobIsBoundedAndOneLine(t *testing.T) {
	g := "github.com/o/" + strings.Repeat("x", 500)
	got := matchingGlob("a.example,"+g, "github.com/o/"+strings.Repeat("x", 500)+"/sub")
	if len(got) > excerptLen || strings.ContainsAny(got, "\n\r") {
		t.Errorf("glob not bounded/one line: %d bytes %q", len(got), got)
	}
	// The FIRST element is not the answer: the one that matches is.
	if got := matchingGlob("a.example,b.example,github.com/o", "github.com/o/r"); got != "github.com/o" {
		t.Errorf("matchingGlob = %q, want the matching element", got)
	}
}

// Round 2 S-a: the exported Wait names a database that is not sum.golang.org
// instead of answering verified, and publishes the name only, not key or URL.
func TestWaitRefusesAnotherDatabase(t *testing.T) {
	rig(t, config{sumdb: "other.example+secretkey https://private.example"}, verifiedOut(mod+"@v1.0.0"))
	r := Wait(rigCtx, []module.Version{{Path: mod, Version: "v1.0.0"}}, Options{})
	if r.Status != StatusNotPublic {
		t.Fatalf("status %s, want not public", r.Status)
	}
	if !strings.Contains(r.Message, "other.example") || strings.Contains(r.Message, "secretkey") || strings.Contains(r.Message, "private.example") {
		t.Errorf("message %q must name the database and nothing after it", r.Message)
	}
}

// Round 2 S-b: a path at or under the scratch main module is refused by Wait,
// and the pin cannot be the prefix of any valid module path.
func TestWaitRefusesThePinnedMainModule(t *testing.T) {
	for _, p := range []string{"sumwait.invalid", "sumwait.invalid/x"} {
		rig(t, config{sumdb: "sum.golang.org"}, verifiedOut(p+"@v1.0.0"))
		r := Wait(rigCtx, []module.Version{{Path: p, Version: "v1.0.0"}}, Options{})
		if r.Status != StatusUnread {
			t.Errorf("%s: status %s, want unread", p, r.Status)
		}
	}
	if err := module.CheckPath(noMatch); err == nil {
		t.Errorf("pin %q is a valid module path: it could match a module", noMatch)
	}
	if err := module.CheckPath(noMatch + "/x"); err == nil {
		t.Errorf("pin %q is a valid module path prefix", noMatch)
	}
}
