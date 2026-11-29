package ghbudget

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FuzzFromHeaders: the three numbers come off the network. Whatever they say, a
// reading that comes back is inside the bounds the rest of the fleet relies on.
func FuzzFromHeaders(f *testing.F) {
	f.Add("5000", "4999", "1", "1795000000", "core", "Sun, 29 Nov 2026 09:00:00 GMT")
	f.Add("0", "0", "", "1", "", "")
	f.Add("99999999999999999999", "-1", "x", "9223372036854775807", "co\x00re", "garbage")
	f.Add(" 5000 ", "5000", "5000", " 1795000000 ", strings.Repeat("a", 100), "")
	f.Fuzz(func(t *testing.T, limit, remaining, used, reset, resource, date string) {
		h := hdr("X-RateLimit-Limit", limit, "X-RateLimit-Remaining", remaining, "X-RateLimit-Used", used,
			"X-RateLimit-Reset", reset, "X-RateLimit-Resource", resource, "Date", date)
		r, ok := FromHeaders(h, time.Unix(1795000000, 0))
		if !ok {
			if r != (Reading{}) {
				t.Fatalf("not ok but %+v", r)
			}
			return
		}
		if r.Limit < 0 || r.Limit > maxCount || r.Used < 0 || r.Used > maxCount || r.Remaining < 0 || r.Remaining > r.Limit ||
			r.Reset.Unix() <= 0 || len(r.Resource) > 40 || r.Source != SourceHeaders {
			t.Fatalf("out of bounds: %+v", r)
		}
	})
}

// FuzzReadLedger: whatever is in the file, no panic, no error, and every call
// that comes back is one a screen may show (fingerprint-shaped token, bounded
// strings).
func FuzzReadLedger(f *testing.F) {
	f.Add([]byte(`{"at":"2026-11-29T10:00:00Z","method":"GET","route":"/r","status":200,"token":"deadbeef"}` + "\n"))
	f.Add([]byte(`{"at":"2026-11-29T10:00:00Z","token":"ghp_0123456789"}` + "\n{"))
	f.Add([]byte("\n\n\x00\xff{{{\n"))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(dir, "calls.jsonl")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, max := range []int64{0, 64, 1 << 10} {
			calls, torn, err := ReadLedger(path, time.Time{}, max)
			if err != nil || torn < 0 {
				t.Fatalf("%v %d", err, torn)
			}
			for _, c := range calls {
				if (c.Token != "" && !fingerprintRE.MatchString(c.Token)) || len(c.Route) > 256 || len(c.Session) > 64 || c.At.IsZero() {
					t.Fatalf("unfit call %+v", c)
				}
			}
			Attribute(calls, time.Time{}, time.Time{}) // must not panic either
		}
	})
}

// FuzzRoute: no query, no host, bounded, whatever the path.
func FuzzRoute(f *testing.F) {
	f.Add("https://api.github.com/repos/o/r/pulls/7?q=secret")
	f.Add("/repos/o/r/contents/a/b/c")
	f.Add("//repos//o")
	f.Add("/repos")
	f.Add("/" + strings.Repeat("a/", 300))
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := url.Parse(raw)
		if err != nil {
			return
		}
		r := Route(u)
		if !strings.HasPrefix(r, "/") || len(r) > 256 || strings.Contains(r, "?") || strings.Contains(r, "://") {
			t.Fatalf("Route(%q) = %q", raw, r)
		}
	})
}
