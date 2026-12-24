package reviewgate

import "testing"

// A hedge CONSTRUCTION is recognised in every inflection of its verb, in any case
// (gitsafe#248 follow-up). Every row fails on main except those marked (main).
func TestHedgedRecognisesConstructions(t *testing.T) {
	for _, tail := range []string{
		". Need another pass.",
		". NEED more passes.",
		". Needed another pass.",
		". Needing one more review.",
		". Needs another pass.", // (main)
		". Requires another pass.",
		". Required a second look.",
		". Retract this.", // (main)
		". Retracting this.",
		". Fine. Waiting for L2.",
		". Fine. Waited on L2.",
		". Fine. Wait for L2.", // (main)
		". Awaiting L2.",
		". Awaits L2.",
		". Fine. On hold.",
		". Fine. Hold off.",
		". Fine. Holding until later.",
		". Fine. Held back.",
		". Fine. Conditionally on L2.",
		". Conditional on L2.", // (main)
		". Subject to L2.",
		". Fine. Excepting L2.",
		". Fine. Except that L2 is open.",
		". Fine. Except for L2.",
		". Fine. Prematurely.",
		". Pre-mature.",
		". Waıting for L2.", // dotless i
		". WAITING FOR L2.",
		". Needs work.",
		". Awaiting.",
		". Fine. Waiting on.",
		". Waiting on the.",
		". Needs more review.",
		". Wait.",
		". Waiting.",
		". Waiting on the review.",
		". Awaiting the author.",
		". Subject to approval.",
		". Subject to the fix.",
		". Merging now would be premature.",
		". Hold until CI.",
		". Requires a second pass.",
		// round 4: refused on main, must stay refused
		". Needs a rebase.",
		". Needs review.",
		". Needs L2.",
		". Needs CI green.",
		". Needs tests.",
		". Needs sign-off.",
		". Needs to be rebased.",
		". Fine, wait for the benchmarks.",
		". Premature, the API is unsettled.",
		". Premature: API unsettled.",
		". Merging prematurely.", // the adverb hedges beside an action word
		// A negator in an earlier clause does not clear a later needs (round-4 review).
		". No blockers, needs a rebase.",
		". No nits, needs CI green.",
		". Nothing blocking, needs tests.",
		". Nothing major, needs review.",
		". Not a blocker, needs a rebase.",
		". Not much to add; needs a rebase.",
		". No regressions; still needs L2.",
		". Cannot reproduce, needs more info.",
		". No nits, needs work.",
		". Not bad, needs changes.",
		". No blockers, needs fixes.",
		". Nothing else needs work.", // needs work/changes/fixes refuse whatever stands before
		". No one needs changes.",
	} {
		if !hedged(tail) {
			t.Errorf("%q: not hedged", tail)
		}
	}
}

// Ordinary review vocabulary is not a hedge (the second review of gitsafe#249):
// every row is accepted on main too, and must stay so.
func TestHedgedLeavesHonestVocabularyAlone(t *testing.T) {
	for _, tail := range []string{
		". The invariant holds.",
		". The bound holds on 32-bit.",
		". No rebase needed.",
		". Nothing else needed.",
		". The race condition is fixed.",
		". Error conditions are handled.",
		". Exception handling is correct.",
		". No exceptions.",
		". The test waits for the goroutine.",
		". Conditionally compiled code is covered.",
		". retraction-free",
		". The waiter and the holder agree.",
		". Neediness is not an issue here.",
		". Documented as not covered.",
		". The lock is held on.",
		". The loop is holding on.",
		". It is waiting on the channel.",
		". The parser requires one pass over the input.",
		". The handler awaits the promise.",
		". The call returns prematurely.",
		". The size is subject to the 4 GiB bound.",
		". Nothing else needs changing.",
		". Nothing needs changing.", // a negator right before needs clears it
		". No wait is introduced.",
		". The worker waits for the goroutine.",
		". The job waits.",
		". It is subject to.",
		". The job is waiting in a queue.",
		". Needed for review.",
		". Needed the review summary.",
		". Needed for a pass of the linter.",
		". Fine on v1.2, no regressions.",
	} {
		if hedged(tail) {
			t.Errorf("%q: hedged", tail)
		}
	}
}

// A construction never spans a sentence end, and a negator in one sentence does
// not combine with an action word in the next.
func TestHedgedIsSentenceScoped(t *testing.T) {
	for _, tail := range []string{
		". Need. Another pass.",
		". Subject. To L2.",
		". On. Holds steady.",
		". Not covered here. Merge is fine.",
		". Merge is fine. Not covered here.",
	} {
		if hedged(tail) {
			t.Errorf("%q: a rule crossed a sentence", tail)
		}
	}
	if !hedged(". No. Merge is fine.") {
		t.Errorf("a lone No. is a hedge")
	}
}

// End to end: the reported miss is refused, honest vocabulary stays supersedable.
// The first row fails on main.
func TestSupersedeEndToEndInflections(t *testing.T) {
	hdr := head + "\nReviewer-agent: " + agentAP + "\n"
	const clean = "Verdict: APPROVE\n"
	if unparseableApproval(hdr + clean + "Verdict: APPROVE. Need another pass.\n") {
		t.Error("Need another pass: classified as skippable")
	}
	for _, line := range []string{
		"Verdict: APPROVE. The invariant holds.\n",
		"Verdict: APPROVE. No rebase needed.\n",
		"Verdict: APPROVE. The race condition is fixed. No exceptions.\n",
	} {
		if !unparseableApproval(hdr + clean + line) {
			t.Errorf("%q: refused", line)
		}
	}
}
