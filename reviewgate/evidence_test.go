package reviewgate

import "testing"

const evidenceSHA = "382815b8d309149b7523255d87f0d37b3d0da640"

func TestRefusingVerdictIsOnlyAWordThatDoesNotApprove(t *testing.T) {
	for body, want := range map[string]bool{
		"":                                      false,
		"no verdict here":                       false,
		"Verdict: MERGE":                        false,
		"Verdict: MERGE-OK at " + evidenceSHA:   false,
		"**Verdict:** SOUND":                    false,
		"Verdict: APPROVE":                      false,
		"Verdict: DEFECT":                       true,
		"Verdict: BLOCK":                        true,
		"Verdict: CHANGES":                      true,
		"Verdict: MERGE\nVerdict: DEFECT":       true,
		"<!--\nVerdict: DEFECT\n-->":            false,
		"> Verdict: DEFECT (quoted from a run)": false,
	} {
		if got := RefusingVerdict(body); got != want {
			t.Errorf("RefusingVerdict(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestUncommentedHidesWhatAReaderDoesNotSee(t *testing.T) {
	for body, want := range map[string]string{
		"a <!-- b --> c": "a  c",
		"a <!-- b":       "a ",
		"a":              "a",
	} {
		if got := Uncommented(body); got != want {
			t.Errorf("Uncommented(%q) = %q, want %q", body, got, want)
		}
	}
}
