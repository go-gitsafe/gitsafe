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

// ⛔ There used to be a TestArithScanIsLinear here: two sizes of the same shape
// timed on the same machine, red when the big one cost more than scaleCeiling
// times the small one. It is GONE, and what follows is the measurement that
// removed it, kept because the obvious next idea is to put it back.
//
// A ratio was already the careful version. An ABSOLUTE ceiling on the clock is
// not a measurement of linearity at all: the healthy scan of 1 800 000 bytes
// took 5.089294416s on a macos-latest runner under -race (job 151016379862,
// which is how this test used to go red against a 5s ceiling) and 1.272582375s
// for the very same input on a developer machine, also under -race -- a 4x
// spread between two HEALTHY machines. A ratio divides that spread out: both
// halves pay the same instrumentation, the same -race factor, the same load.
//
// The window was measured at both ends, not guessed: arithEndAt was ablated
// back to the quadratic scan (one added line, `match = parenMatch(cmd)`) and
// the test re-run. Ablated, per shape:
//
//	nested  16.89   (150 000 -> 600 000 bytes: 18.9s -> 5m19s)
//	mixed   11.27   (199 998 -> 799 998 bytes: 29.3s -> 5m29s)
//	dollar   8.11   (666 668 -> 2 666 668 bytes: 3.0ms -> 24.5ms)  <- see below:
//	                this one measured NOTHING; the pass count proves the ablated
//	                scan never ran twice on that shape.
//
// Then the HEALTHY ratios, on this machine, which carries ~25 agent sessions:
//
//	load 36, sizes as then:  six ratios, 3.63 to 5.23 (which belonged to which
//	                         shape was not recorded, so they are one set)
//	load 66:                 nested 7.97, mixed 3.98, dollar 9.58
//	load 39, nested 600 kB:  4.98
//	load 55, nested 600 kB:  7.16;  mixed 1 000 kB: 9.97
//
// Read the `dollar` line: 9.58 healthy against 8.11 ABLATED. For that shape the
// instrument ranked the fix BELOW the defect -- so no ceiling placed on it can
// mean anything, whichever side of 8.11 it falls. `dollar` was dropped first,
// and the floor raised to 50 ms so no shape would be judged on a 1.1 ms
// measurement (taking the shortest of several runs does not rescue one that
// small). Sized up to clear that floor, `mixed` then measured 9.97 against its
// own ablated 11.27: a 13% margin is a coin toss, not a gate. And `nested`,
// the one shape with a real separation, moved 4.98 -> 7.16 on nothing but the
// load average going 39 -> 55, against a ceiling of 8.
//
// A gate whose verdict is set by the load average of the machine it runs on is
// not evidence about this package. What replaced it is below: the SAME property
// -- one pass over the text, not one per `((` -- read off a counter instead of
// a clock, which no load can move, which covers all three shapes including the
// two the clock could not judge, and whose own ablation control runs in
// seconds rather than the 2369s the clock's control took.
const (
	scaleFactor = 4 // the big input is scaleFactor times the small one
)

// arithShape is one input generator whose shape made the old scan quadratic:
// every "$((" or "((" start rescanned to the end. n is the size at which the
// shape is cheap enough to build and still carries its own red.
type arithShape struct {
	mk func(n int) string
	n  int
}

// nestedParens is "(" n times then "x)" n times: every "((" matches a far ")"
// that is preceded by x, so none is arithmetic and each used to rescan to the
// end (measured before the fix: 276 ms at 60 kB, 4.5 s at 240 kB, 26.9 s at
// 600 kB).
func nestedParens(n int) string { return strings.Repeat("(", n) + strings.Repeat("x)", n) }

// arithShapes are the shapes the linearity gate feeds on. The sizes are small
// on purpose: counting passes separates a per-text pass from a per-`((` one at
// ANY size, so nothing here has to be slow enough to time. The clock needed
// sizes a quarter of a minute wide and a floor under them; this does not.
func arithShapes() map[string]arithShape {
	return map[string]arithShape{
		"nested": {nestedParens, 50_000},
		"dollar": {func(n int) string { return "ls " + strings.Repeat("$((", n/3) + strings.Repeat("x)", n/3) }, 150_000},
		"mixed":  {func(n int) string { return nestedParens(n/2) + strings.Repeat("$((a) ", n/12) }, 60_000},
	}
}

// TestArithScanPassesOverTextOnce is the linearity gate, and it has no clock in
// it. tokenize makes exactly ONE pass over the text to pair its parentheses;
// the quadratic scan made one per `((`. Counting the passes separates those two
// by construction, at every size, under any load. A count that grows with the
// text is the regression; a count that does not is the fix.
//
// ⛔ Verified by ablation, not by reasoning. With `match = parenMatch(cmd)` put
// back inside arithEndAt, measured:
//
//	nested  50 000 pass(es) -> 200 000   RED
//	mixed   30 002 pass(es) -> 120 002   RED
//	dollar       1 pass     ->       1   unchanged
//
// Healthy, same run: exactly 1 for all three. ⛔ Read the `dollar` row: that
// shape does not reach arithEndAt a second time through CheckIn, so the ablated
// scan has nothing to repeat on it. It is kept because it asserts the per-text
// property over a text full of `$((`, NOT because it guards the regression --
// and it is the proof that the clock's ablated 8.11 for `dollar` never measured
// the defect at all (see above): for that one shape, BOTH of the clock's
// numbers were noise, which is why a healthy 9.58 could sit above them.
func TestArithScanPassesOverTextOnce(t *testing.T) {
	for name, c := range arithShapes() {
		var passes [2]int64
		for k, n := range [2]int{c.n, c.n * scaleFactor} {
			cmd := c.mk(n)
			before := parenMatchCalls.Load()
			CheckIn(cmd, home, "")
			passes[k] = parenMatchCalls.Load() - before
		}
		t.Logf("%s: %d pass(es) at %d bytes, %d at %d bytes", name,
			passes[0], len(c.mk(c.n)), passes[1], len(c.mk(c.n*scaleFactor)))
		if passes[0] < 1 {
			t.Errorf("%s: %d pass(es) over the text: the counter is not being reached, so this test measures nothing", name, passes[0])
		}
		if passes[1] != passes[0] {
			t.Errorf("%s: %dx the input took %d pass(es) over the text against %d: the pass is per `((` again, not per text",
				name, scaleFactor, passes[1], passes[0])
		}
	}
}
