package stalebase

import "testing"

// In a delete, rename or copy the second name is another branch, not a
// starting point: refusing `branch -D ab/none ab/memo` read ab/memo as a base.
func TestDeleteRenameAndCopyTakeNoStartingPoint(t *testing.T) {
	for _, cmd := range []string{
		"git branch -D ab/none ab/memo ab/pool ab/both",
		"git -C /x/y branch -D ab/none ab/memo ab/pool ab/both",
		"git branch -d ab/none ab/memo",
		"git branch --delete ab/none ab/memo",
		"git branch -df ab/none ab/memo",
		"git branch -fD ab/none ab/memo",
		"git branch -m old origin/new",
		"git branch -M old origin/new",
		"git branch --move old origin/new",
		"git branch -c old origin/new",
		"git branch -C old origin/new",
		"git branch --copy old origin/new",
		"git branch -r -d origin/a origin/b",
	} {
		if f := Check(cmd); f.Found() {
			t.Errorf("Check(%q) = %+v, want it let through", cmd, f)
		}
	}
}

// Creating from a remote-tracking ref stays refused, with flags around it.
func TestCreatingFromARemoteRefIsStillRefused(t *testing.T) {
	for _, cmd := range []string{
		"git branch new origin/old",
		"git branch -f new origin/old",
		"git branch --track new origin/old",
		"git branch -t new origin/old",
		"git -C /x branch new origin/main",
		"git branch -- new origin/old",
	} {
		if f := Check(cmd); !f.Found() || f.Rule != "stale-base" {
			t.Errorf("Check(%q) = %+v, want a stale-base refusal", cmd, f)
		}
	}
}
