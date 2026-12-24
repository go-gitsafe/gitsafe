package main

import (
	"reflect"
	"testing"
)

// remoteTips is askRemote's held tips, and nothing at all when the remote gave
// no usable answer (nil). A mutant that reads the tips of a nil answer panics;
// the recover turns that into a failed assertion instead of luck. The test
// drives realRemoteTips, the closure as written, because TestMain replaces
// remoteTips itself.
func TestRemoteTipsOfNoAnswerIsNothing(t *testing.T) {
	saved := askRemote
	t.Cleanup(func() { askRemote = saved })

	askRemote = func(string) *remoteAnswer { return nil }
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("remoteTips panicked on a nil answer: %v", r)
			}
		}()
		if got := realRemoteTips("https://example.invalid/x/y.git"); got != nil {
			t.Errorf("no answer: remoteTips = %v, want nil", got)
		}
	}()

	askRemote = func(string) *remoteAnswer {
		return &remoteAnswer{held: []string{"abc", "def"}, total: 3, complete: true}
	}
	if got := realRemoteTips("https://example.invalid/x/y.git"); !reflect.DeepEqual(got, []string{"abc", "def"}) {
		t.Errorf("an answer: remoteTips = %v, want the held tips", got)
	}
}
