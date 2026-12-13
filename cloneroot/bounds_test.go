package cloneroot

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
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
// the evidence (before the fix: gigabytes and 25 s of CPU). There is no clock
// here: the ceiling is the gate, and a duration under the load of this machine
// can only produce a false red.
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
		var f Finding
		got := allocated(func() { f = CheckIn(cmd, home, "") })
		t.Logf("%.50s: %d bytes allocated", cmd, got)
		if !f.Found() {
			t.Errorf("not refused: %.60s", cmd)
		}
		if got > ceiling {
			t.Errorf("%.60s: allocated %d bytes deciding, ceiling %d", cmd, got, ceiling)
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

// ⛔ The linearity gate has no clock in it, and the reason is measured. A ratio
// of two timings was the careful version and still failed: the healthy scan of
// 1 800 000 bytes took 5.09 s on a CI runner and 1.27 s on a developer machine
// (a 4x spread between two HEALTHY machines), and at a 1-minute load of 66 the
// healthy `$((` ratio was 9.58 against 8.11 ABLATED. What replaced it counts
// STEPS: the bytes the parenthesis scan walks (arithScanSteps), read before and
// after one command, at two sizes of one shape.
//
// ⛔ The counter used to sit at the ENTRY of parenMatch and counted calls, which
// is one per tokenize whatever the scan costs: with the quadratic scan restored
// byte for byte it read "1 pass -> 1 pass, green" while the work grew x16.0.
// A gate is only worth what its counter counts.

// scaleFactor is how much bigger the large input is than the small one; a linear
// scan grows its steps by about that factor, a quadratic one by its square.
const (
	scaleFactor = 2
	// maxGrowth is the allowed growth of the steps: the factor and ~10% for the
	// constant parts that do not scale with the text.
	maxGrowth = 2.2
)

// arithShape is one input generator whose shape made the old scan quadratic:
// every "((" start rescanned to the end. n is the size of the small input.
type arithShape struct {
	mk func(n int) string
	n  int
}

// nestedParens is "(" n times then "x)" n times: every "((" matches a far ")"
// that is preceded by x, so none is arithmetic and each used to rescan to the
// end.
func nestedParens(n int) string { return strings.Repeat("(", n) + strings.Repeat("x)", n) }

// arithShapes are the shapes the linearity gate feeds on, each quadratic under
// the defect (the old scan ran from every `((` outside a word to the end).
func arithShapes() map[string]arithShape {
	return map[string]arithShape{
		"nested": {nestedParens, 4_000},
		"mixed":  {func(n int) string { return nestedParens(n/2) + strings.Repeat(" ((a) ", n/12) }, 6_000},
	}
}

// linearVerdict judges one scanner: steps(n) is the work it did on an input of
// n bytes. It returns "" when doubling the input grew the steps by at most
// maxGrowth, and the reason otherwise. It takes the scanner as a function so the
// assertion can be run against a scanner KNOWN to be quadratic
// (TestTheLinearityVerdictRefusesAQuadraticScanner).
func linearVerdict(steps func(n int) int64, n int) string {
	small, big := steps(n), steps(n*scaleFactor)
	if small < 1 {
		return fmt.Sprintf("%d steps at %d bytes: the counter is not reached, so this measures nothing", small, n)
	}
	if g := float64(big) / float64(small); g > maxGrowth {
		return fmt.Sprintf("%dx the input grew the steps %d -> %d (x%.2f, allowed x%.1f): the scan is not linear", scaleFactor, small, big, g, maxGrowth)
	}
	return ""
}

// TestArithScanStepsGrowLinearly reads arithScanSteps across one command at two
// sizes of each shape.
func TestArithScanStepsGrowLinearly(t *testing.T) {
	for name, c := range arithShapes() {
		steps := func(n int) int64 {
			cmd := c.mk(n)
			before := arithScanSteps.Load()
			CheckIn(cmd, home, "")
			return arithScanSteps.Load() - before
		}
		if v := linearVerdict(steps, c.n); v != "" {
			t.Errorf("%s: %s", name, v)
		}
	}
}

// quadraticScan is the defect itself, in the test file: a scan from every `(`
// to its balancing parenthesis, counted per byte walked, as the old arithEnd
// did. It is the reference the verdict must refuse.
func quadraticScan(n int) int64 {
	cmd := nestedParens(n)
	var steps int64
	for i := 0; i+1 < len(cmd); i++ {
		if cmd[i] == '(' && cmd[i+1] == '(' {
			depth := 0
			for j := i; j < len(cmd); j++ {
				steps++
				if cmd[j] == '(' {
					depth++
				} else if cmd[j] == ')' {
					if depth--; depth == 0 {
						break
					}
				}
			}
		}
	}
	return steps
}

// TestTheLinearityVerdictRefusesAQuadraticScanner is the self-test of the
// assertion: the same helper that judges the real scan must REFUSE a scan that
// is quadratic, and a counter that never moves, and accept a linear one.
func TestTheLinearityVerdictRefusesAQuadraticScanner(t *testing.T) {
	if v := linearVerdict(quadraticScan, 1000); v == "" || !strings.Contains(v, "not linear") {
		t.Errorf("a quadratic scan was not refused: %q", v)
	}
	if v := linearVerdict(func(int) int64 { return 0 }, 1000); v == "" || !strings.Contains(v, "not reached") {
		t.Errorf("a counter that never moves was not refused: %q", v)
	}
	if v := linearVerdict(func(n int) int64 { return int64(n) }, 1000); v != "" {
		t.Errorf("a linear scan was refused: %q", v)
	}
}
