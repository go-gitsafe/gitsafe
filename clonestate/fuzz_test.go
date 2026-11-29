package clonestate

import (
	"strings"
	"testing"
)

// FuzzParse feeds the three text parsers whatever git (or a hostile repo
// config) can print: they must never panic and must keep their invariants.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"3\t4\n", "0 0", "", " M a\x00?? b\x00R  new\x00old\x00", "!! x\x00",
		"https://github.com/a/b.git", "git@github.com:a/b.git", "ssh://git@github.com/a/b",
		"https://github.com.evil.io/a/b", "-1 2", "\x00\x00\x00", "R", "R \x00",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, b, ok := parseCounts(s)
		if ok && (a < 0 || b < 0) {
			t.Fatalf("negative count from %q", s)
		}
		if !ok && (a != 0 || b != 0) {
			t.Fatalf("counts without ok from %q", s)
		}
		d, u := countStatus(s)
		if d < 0 || u < 0 || d+u > strings.Count(s, "\x00")+1 {
			t.Fatalf("countStatus(%q) = %d,%d", s, d, u)
		}
		if slug := githubSlug(s); slug != "" {
			o, r, found := strings.Cut(slug, "/")
			if !found || o == "" || r == "" || strings.Contains(r, "/") {
				t.Fatalf("githubSlug(%q) = %q", s, slug)
			}
		}
	})
}
