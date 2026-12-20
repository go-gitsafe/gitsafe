package msgfile

import "testing"

// readerSubWords (the pre-check) must cover every key of readerSubs: a reader
// the pre-check does not name is dismissed before the walk sees it.
func TestPrecheckNamesEveryReaderSubcommand(t *testing.T) {
	for sub := range readerSubs {
		found := false
		for _, s := range readerSubWords {
			if len(s) <= len(sub) && sub[:len(s)] == s || s == sub {
				found = true
			}
		}
		if !found {
			t.Errorf("readerSubs has %q that readerSubWords does not cover", sub)
		}
		if !mayInvolve("git " + sub + " -F /x") {
			t.Errorf("mayInvolve dismisses git %s -F", sub)
		}
	}
}
