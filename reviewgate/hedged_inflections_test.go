package reviewgate

import "testing"

// A hedge word is recognised in every English inflection (number, tense, case),
// not by a fixed list of spellings (gitsafe#248 follow-up).
func TestHedgedRecognisesInflections(t *testing.T) {
	for _, tail := range []string{
		". Need another pass.",
		". NEED more passes.",
		". Needed another pass.",
		". Needing another pass.",
		". Needs another pass.",
		". Retract this.",
		". Retracting this.",
		". Fine. Waiting for L2.",
		". Fine. Waits for L2.",
		". Fine. Waited for L2.",
		". Fine. Holding until later.",
		". Fine. Holds for now.",
		". Fine. Held back.",
		". Fine. Conditionally.",
		". Fine. Conditions apply.",
		". Fine. Prematurely.",
		". Fine. With one exception.",
		". Fine. Excepting L2.",
	} {
		if !hedged(tail) {
			t.Errorf("%q: not hedged", tail)
		}
	}
}

// Words that merely share letters with a hedge stem are not hedges, and a hedge
// word in a sentence of its own does not leak into the sentences around it: the
// negator rule stays sentence-scoped.
func TestHedgedKeepsDescriptionAndSentenceScope(t *testing.T) {
	for _, tail := range []string{
		". Fine.",
		". The waiter and the holder agree.",
		". Neediness is not an issue here.",
		". Documented as not covered.",
		". Fine on v1.2, no regressions.",
		". No. Merge is fine.",
	} {
		if tail == ". No. Merge is fine." {
			if !hedged(tail) { // "No." alone is a hedge: sentence-scoped, own sentence
				t.Errorf("%q: the lone No. must hedge", tail)
			}
			continue
		}
		if hedged(tail) {
			t.Errorf("%q: hedged", tail)
		}
	}
	// A negator in one sentence and an action word in the next do not combine.
	for _, tail := range []string{
		". Not covered here. Merge is fine.",
		". Merge is fine. Not covered here.",
	} {
		if hedged(tail) {
			t.Errorf("%q: cross-sentence negator and action word combined", tail)
		}
	}
}
