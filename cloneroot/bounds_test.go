package cloneroot

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// allocated is the bytes the process allocated while f ran (TotalAlloc is
// cumulative, so it does not depend on when the collector runs).
func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// The count of a brace sequence is computed in unsigned arithmetic: the span
// of the whole int64 range does not wrap, and the bound is reached.
func TestSequenceCountCannotOverflow(t *testing.T) {
	for _, body := range []string{
		"-9223372036854775808..9223372036854775807",
		"9223372036854775807..-9223372036854775808",
		"-9223372036854775808..9223372036854775807..1",
		"0..9223372036854775807",
		"-1..9223372036854775807",
		"-9223372036854775808..0..3",
		"1..1000000000000",
	} {
		els, isSeq := sequence(body)
		if !isSeq || els != nil {
			t.Errorf("sequence(%q) = %d words, isSeq=%v; want the bound (nil, true)", body, len(els), isSeq)
		}
	}
	for body, n := range map[string]int{"1..3": 3, "3..1": 3, "-2..2..2": 3, "a..e": 5} {
		if els, isSeq := sequence(body); !isSeq || len(els) != n {
			t.Errorf("sequence(%q) = %v, %v; want %d words", body, els, isSeq, n)
		}
	}
}

// The bomb: the refusal is asserted AND its effect is measured. The bytes
// allocated while deciding stay under a ceiling, with the collector held to
// 256 MiB. ulimit -v is not enforceable on darwin, so the measured effect is
// the evidence (before the fix: gigabytes and 25 s of CPU).
func TestBracesBombIsRefusedWithBoundedMemory(t *testing.T) {
	old := debug.SetMemoryLimit(256 << 20)
	defer debug.SetMemoryLimit(old)
	const ceiling = 4 << 20 // measured: 1-65 KB per command
	for _, cmd := range []string{
		"ls {-9223372036854775808..9223372036854775807}",
		"ls -d " + root + "/{-9223372036854775808..9223372036854775807}",
		"ls {a..z}{a..z}{a..z}{a..z}{a..z}{a..z}",
		"ls {1..255}{1..255}{1..255}",
		"ls " + strings.Repeat("{0..9223372036854775807}", 8),
	} {
		start := time.Now()
		var f Finding
		got := allocated(func() { f = CheckIn(cmd, home, "") })
		t.Logf("%.50s: %d bytes allocated, %v", cmd, got, time.Since(start))
		if !f.Found() {
			t.Errorf("not refused: %.60s", cmd)
		}
		if got > ceiling {
			t.Errorf("%.60s: allocated %d bytes deciding, ceiling %d", cmd, got, ceiling)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%.60s: took %v", cmd, d)
		}
	}
}

// The assignments remembered are bounded and the bound REFUSES: from the
// maxVars-th placeable assignment on, the line is not trusted.
func TestAssignmentBoundRefuses(t *testing.T) {
	// n assignments of the root, then a listing through the LAST one.
	line := func(n int, value string) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "V%d=%s; ", i, value)
		}
		if n == 0 {
			return "true"
		}
		fmt.Fprintf(&b, "ls -d $V%d/go-*", n-1)
		return b.String()
	}
	for _, c := range []struct {
		n       int
		value   string
		refused bool
	}{
		{0, root, false},
		{1, root, true},
		{maxVars - 2, root, true},
		{maxVars - 1, root, true},
		{maxVars, root, true},
		{maxVars + 1, root, true},
		{200, root, true},
		{200, "relative", false}, // not placeable: nothing is remembered
	} {
		f := CheckIn(line(c.n, c.value), home, "")
		if f.Found() != c.refused {
			t.Errorf("%d assignments of %q: refused=%v, want %v (%+v)", c.n, c.value, f.Found(), c.refused, f)
		}
	}
}

// arithEnd and the tokenizer are linear in the input. Each shape below made
// the old scan quadratic: every "$((" or "((" start rescanned to the end.
func TestArithScanIsLinear(t *testing.T) {
	// "(" n times then "x)" n times: every "((" matches a far ")" that is
	// preceded by x, so none is arithmetic and each used to rescan to the end
	// (measured before the fix: 276 ms at 60 kB, 4.5 s at 240 kB, 26.9 s at 600 kB).
	nested := func(n int) string { return strings.Repeat("(", n) + strings.Repeat("x)", n) }
	for name, mk := range map[string]func(n int) string{
		"nested": nested,
		"dollar": func(n int) string { return "ls " + strings.Repeat("$((", n/3) + strings.Repeat("x)", n/3) },
		"mixed":  func(n int) string { return nested(n/2) + strings.Repeat("$((a) ", n/12) },
	} {
		// An absolute ceiling, not a ratio: a ratio of two timings flakes under
		// load. 600 kB took 26.9 s with the quadratic scan and tens of
		// milliseconds with the linear one, so 5 s is 100x of noise on the one
		// side and 5x under the defect on the other.
		big := mk(600_000)
		st := time.Now()
		CheckIn(big, home, "")
		tb := time.Since(st)
		t.Logf("%s: %v for %d bytes", name, tb, len(big))
		if tb > 5*time.Second {
			t.Errorf("%s: %d bytes took %v (the linear scan takes milliseconds)", name, len(big), tb)
		}
	}
}
