package cloneroot

import (
	"path"
	"strings"
	"testing"
)

// FuzzCheckIn feeds the clone-root rule arbitrary command text, which is what
// the hook hands it. Properties: it never panics, it answers the same twice,
// a NUL is refused by name, and a refusal quotes at most 80 bytes of the word.
// The corpus is committed under testdata/fuzz/FuzzCheckIn.
const (
	fuzzAllocBase    = 32 << 20
	fuzzAllocPerByte = 4 << 10
)

func FuzzCheckIn(f *testing.F) {
	for _, s := range []string{
		"ls -d " + root + "/go-*",
		`ls -d "${HOME}"/Documents/VCS/GIT/localhost/go-*`,
		`ls -d "${HOME:-x,y}"/Documents/VCS/GIT/localhost/go-*`,
		"((cd /var); ls go-*)",
		"((x=1 ; ls go-*",
		"ls " + strings.Repeat("{a,b}", 9),
		"ls {1..257}",
		"R=" + root + `; ls -d "${R}"/go-*`,
		"bash -c 'ls go-*'",
		"cat <<'EOF'\nls go-*\nEOF",
		"echo $((1 * 2)) ; ls $'go-*'",
		"find " + root + " -maxdepth 1 -name 'go-*'",
		"ls {-9223372036854775808..9223372036854775807}",
		"ls $((:); ls -d " + root + "/go-*)",
		"ls ${NOPE:-" + root + "}/go-*",
		strings.Repeat("(", 300) + strings.Repeat("x)", 300),
		"${", "\"${", "$((", "((", "{", "\\", "ls\x00",
	} {
		f.Add(s, "", home)
		f.Add(s, root, home)
	}
	f.Fuzz(func(t *testing.T, cmd, cwd, h string) {
		// Cost: the bytes allocated deciding are bounded by a constant (the
		// brace and parameter bounds) plus a per-byte allowance (the
		// tokenizer's copies); a quadratic or exponential input exceeds it.
		var a Finding
		got := allocated(func() { a = CheckIn(cmd, h, cwd) })
		if limit := uint64(fuzzAllocBase + fuzzAllocPerByte*len(cmd)); got > limit {
			t.Fatalf("allocated %d bytes for %d input bytes (limit %d)", got, len(cmd), limit)
		}
		if b := CheckIn(cmd, h, cwd); a != b {
			t.Fatalf("two answers: %+v and %+v", a, b)
		}
		if a.Found() && len(a.Match) > 80+len("…") {
			t.Fatalf("match of %d bytes", len(a.Match))
		}
		if strings.IndexByte(cmd, 0) >= 0 && path0(h) && a.Rule != "nul" {
			t.Fatalf("a NUL command: %+v", a)
		}
	})
}

// path0 reports whether home is one the rule can place (CheckIn allows at once
// with no home, before it reads the command).
func path0(h string) bool {
	c := path.Clean(h)
	return c != "." && c != "/"
}
