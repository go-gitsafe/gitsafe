package cloneroot

import (
	"strconv"
	"strings"
)

// sequence reads the body of a sequence expression `x..y[..incr]` (two
// integers or two single letters, Bash manual, Brace Expansion): isSeq is
// false for any other body, and els is nil for a sequence of more than
// maxWords elements. Zero padding is not reproduced: a name made of digits
// cannot hold a glob character either way (TestExpandBraces, sequence rows).
//
// The size of the sequence is computed in uint64: the difference of two int64
// (`{-9223372036854775808..9223372036854775807}`) does not fit an int64, and
// an overflowed count that reads small made the loop below run for 2^64 steps
// (TestSequenceCountCannotOverflow). The loop runs on a counter bounded by
// maxWords, never on the value of the expansion.
func sequence(body string) (els []string, isSeq bool) {
	parts := strings.Split(body, "..")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, false
	}
	step := uint64(1)
	if len(parts) == 3 {
		n, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return nil, false
		}
		if n != 0 {
			step = absU(n)
		}
	}
	a, errA := strconv.ParseInt(parts[0], 10, 64)
	z, errZ := strconv.ParseInt(parts[1], 10, 64)
	letters := false
	if errA != nil || errZ != nil {
		// zsh takes ANY single character as an endpoint, not only a letter:
		// `a{/../}b` is `a/b` (zsh -f, measured), so `{/../}` can rebuild a `..`
		// that a text read would fold away. bash 3.2 keeps such a word literal;
		// the package models zsh, the shell of the hook, and over-expanding for
		// bash only judges one more alternative.
		if errA == nil || errZ == nil { // an integer beside a character is no sequence
			return nil, false
		}
		if len(parts[0]) != 1 || len(parts[1]) != 1 || parts[0][0] >= 0x80 || parts[1][0] >= 0x80 {
			return nil, false
		}
		a, z, letters = int64(parts[0][0]), int64(parts[1][0]), true
	}
	dir, span := int64(1), uint64(z)-uint64(a) // exact modulo 2^64: z >= a
	if z < a {
		dir, span = -1, uint64(a)-uint64(z)
	}
	count := span / step // steps after the first element
	if count >= maxWords {
		return nil, true
	}
	// The loop is clamped a second time, by a min() rather than by a test: the
	// clamp is not a branch, so nothing can delete it, and the loop cannot run
	// more than maxWords times whatever the bound above says. Without it the
	// bound above is the ONLY thing between this loop and 2^64 iterations, and
	// removing it makes the suite HANG -- a mutation sweep reads a hang as "no
	// answer", which is not a caught mutant. With it, removing the bound
	// returns maxWords words instead of none: a wrong answer, caught by
	// TestSequenceBound and TestSequenceCountCannotOverflow in milliseconds and
	// within bounded memory.
	limit := min(count, uint64(maxWords-1))
	for k := uint64(0); k <= limit; k++ {
		v := a + dir*int64(k*step) // k*step <= span, so v stays between a and z
		if letters {
			els = append(els, string(rune(v)))
		} else {
			els = append(els, strconv.FormatInt(v, 10))
		}
	}
	return els, true
}

// absU is |n| as a uint64, MinInt64 included.
func absU(n int64) uint64 {
	if n < 0 {
		return -uint64(n)
	}
	return uint64(n)
}
