package ghbudget

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Both sides of every bound: what is exactly at the limit is accepted, one past
// it is refused.
func TestParseCallBounds(t *testing.T) {
	base := func() Call {
		return Call{At: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC), Method: "GET", Route: "/r", Status: 200}
	}
	line := func(c Call, pad int) []byte {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return append(b, []byte(strings.Repeat(" ", pad))...)
	}
	for _, c := range []struct {
		name string
		mod  func(*Call)
		ok   bool
	}{
		{"status 0", func(c *Call) { c.Status = 0 }, true},
		{"status -1", func(c *Call) { c.Status = -1 }, false},
		{"status 999", func(c *Call) { c.Status = 999 }, true},
		{"status 1000", func(c *Call) { c.Status = 1000 }, false},
		{"limit max", func(c *Call) { c.Limit = maxCount }, true},
		{"limit max+1", func(c *Call) { c.Limit = maxCount + 1 }, false},
		{"used max", func(c *Call) { c.Used = maxCount }, true},
		{"used max+1", func(c *Call) { c.Used = maxCount + 1 }, false},
		{"remaining max", func(c *Call) { c.Remaining = maxCount }, true},
		{"remaining max+1", func(c *Call) { c.Remaining = maxCount + 1 }, false},
		{"remaining -1", func(c *Call) { c.Remaining = -1 }, false},
		{"session 64", func(c *Call) { c.Session = strings.Repeat("s", 64) }, true},
		{"session 65", func(c *Call) { c.Session = strings.Repeat("s", 65) }, false},
		{"program 64", func(c *Call) { c.Program = strings.Repeat("p", 64) }, true},
		{"program 65", func(c *Call) { c.Program = strings.Repeat("p", 65) }, false},
		{"method 16", func(c *Call) { c.Method = strings.Repeat("M", 16) }, true},
		{"method 17", func(c *Call) { c.Method = strings.Repeat("M", 17) }, false},
		{"route 256", func(c *Call) { c.Route = strings.Repeat("r", 256) }, true},
		{"route 257", func(c *Call) { c.Route = strings.Repeat("r", 257) }, false},
		{"resource 40", func(c *Call) { c.Resource = strings.Repeat("a", 40) }, true},
		{"resource 41", func(c *Call) { c.Resource = strings.Repeat("a", 41) }, false},
		{"fingerprint", func(c *Call) { c.Token = "0123abcd" }, true},
		{"fingerprint upper", func(c *Call) { c.Token = "0123ABCD" }, false},
		{"fingerprint 9", func(c *Call) { c.Token = "0123abcd0" }, false},
	} {
		x := base()
		c.mod(&x)
		if _, ok := parseCall(line(x, 0)); ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}
	}
	// The raw line: 2*maxLine-1 bytes is read, 2*maxLine is not.
	n := len(line(base(), 0))
	if _, ok := parseCall(line(base(), maxLine*2-1-n)); !ok {
		t.Error("a line of 2*maxLine-1 bytes was refused")
	}
	if _, ok := parseCall(line(base(), maxLine*2-n)); ok {
		t.Error("a line of 2*maxLine bytes was read")
	}
}

func TestFromHeadersBounds(t *testing.T) {
	local := time.Unix(1795000000, 0)
	h := func(limit, remaining, reset string) map[string]string {
		return map[string]string{"X-RateLimit-Limit": limit, "X-RateLimit-Remaining": remaining, "X-RateLimit-Reset": reset}
	}
	max := fmt.Sprint(maxCount)
	over := fmt.Sprint(maxCount + 1)
	for _, c := range []struct {
		name string
		m    map[string]string
		ok   bool
	}{
		{"remaining == limit", h("5", "5", "1795000000"), true},
		{"remaining == limit+1", h("5", "6", "1795000000"), false},
		{"limit max", h(max, "1", "1795000000"), true},
		{"limit max+1", h(over, "1", "1795000000"), false},
		{"remaining max", h(max, max, "1795000000"), true},
		{"remaining max+1", h(max, over, "1795000000"), false},
		{"reset 1", h("5", "1", "1"), true},
		{"reset 2^40", h("5", "1", fmt.Sprint(int64(1)<<40)), true},
		{"reset 2^40+1", h("5", "1", fmt.Sprint(int64(1)<<40+1)), false},
		{"limit 0 remaining 0", h("0", "0", "1795000000"), true},
	} {
		hd := hdr()
		for k, v := range c.m {
			hd.Set(k, v)
		}
		if _, ok := FromHeaders(hd, local); ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}
	}
	for s, want := range map[string]string{
		strings.Repeat("a", 40): strings.Repeat("a", 40),
		strings.Repeat("a", 41): "",
		"a09z_-":                "a09z_-",
		"`":                     "", "{": "", "/": "", ":": "", "A": "", " ": "",
		"": "",
	} {
		if got := cleanResource(s); got != want {
			t.Errorf("cleanResource(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestCleanErr(t *testing.T) {
	e := errors.New("plain")
	if got := cleanErr(e, ""); got != e {
		t.Errorf("an empty token rewrote the error: %v", got)
	}
	if got := cleanErr(e, "tok"); got != e {
		t.Errorf("an error without the token was rewritten: %v", got)
	}
	if got := cleanErr(errors.New("a tok b tok"), "tok"); got.Error() != "a <token> b <token>" {
		t.Errorf("got %q", got)
	}
}

func TestAppendCallLineBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	c := Call{At: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC), Method: "GET", Route: ""}
	b, _ := json.Marshal(c)
	pad := func(total int) Call { // a call whose JSON line (without the newline) has total bytes
		x := c
		x.Route = strings.Repeat("r", total-len(b))
		return x
	}
	if err := appendCall(path, pad(maxLine-1)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != maxLine {
		t.Fatalf("a line of maxLine-1 bytes was not written whole: %v %v", fi, err)
	}
	other := filepath.Join(t.TempDir(), "d.jsonl")
	if err := appendCall(other, pad(maxLine)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Error("a line that cannot be appended atomically was written")
	}
}

func TestAppendCallFailuresAreErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := Call{At: time.Now(), Method: "GET", Status: 200}
	if err := appendCall(filepath.Join(file, "sub", "c.jsonl"), c); err == nil {
		t.Error("a directory that cannot be created was ignored")
	}
	if os.Geteuid() == 0 {
		return
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := appendCall(filepath.Join(ro, "c.jsonl"), c); err == nil {
		t.Error("an unwritable directory was ignored")
	}
}

func TestReadLedgerRotatedFileProblems(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "calls.jsonl")
	ln := `{"at":"2026-11-29T10:00:00Z","method":"GET","route":"/r","status":200}` + "\n"
	if err := os.WriteFile(path, []byte(ln), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".1", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLedger(path, time.Time{}, 0); err == nil {
		t.Error("an unreadable rotated ledger read as empty")
	}
	// The rotated file comes first, the current one after: oldest first.
	os.Remove(path + ".1")
	old := strings.Replace(ln, "10:00:00", "09:00:00", 1)
	if err := os.WriteFile(path+".1", []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	calls, _, err := ReadLedger(path, time.Time{}, 0)
	if err != nil || len(calls) != 2 || !calls[0].At.Before(calls[1].At) {
		t.Errorf("%v %v", calls, err)
	}
	// The byte bound is shared: the current file's tail takes it first.
	calls, _, _ = ReadLedger(path, time.Time{}, int64(len(ln)))
	if len(calls) != 1 || calls[0].At.Hour() != 10 {
		t.Errorf("shared bound: %+v", calls)
	}
}

func TestDefaultLedgerPathWithoutAHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "")
	if got := DefaultLedgerPath(); got != "" {
		t.Errorf("%q", got)
	}
}

func TestAttributeOrderIsDeterministic(t *testing.T) {
	const r = 1795000000
	// Equal units: ordered by session, then program. Two tokens in one window: by token.
	a := call("B", "x", 1, r, "core")
	b := call("A", "y", 2, r, "core")
	c := call("A", "x", 3, r, "core")
	for _, in := range [][]Call{{a, b, c}, {c, b, a}, {b, a, c}} {
		got := Attribute(in, time.Time{}, time.Time{})[0].By
		if len(got) != 3 || got[0].Session != "A" || got[0].Program != "x" || got[1].Program != "y" || got[2].Session != "B" {
			t.Errorf("%+v", got)
		}
	}
	t1, t2 := call("A", "p", 1, r, "core"), call("A", "p", 1, r, "core")
	t1.Token, t2.Token = "bbbbbbbb", "aaaaaaaa"
	for _, in := range [][]Call{{t1, t2}, {t2, t1}} {
		got := Attribute(in, time.Time{}, time.Time{})
		if len(got) != 2 || got[0].Token != "aaaaaaaa" {
			t.Errorf("%+v", got)
		}
	}
}
