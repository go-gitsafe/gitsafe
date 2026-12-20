package main

import (
	"reflect"
	"testing"
)

// heldTips is an answer's held tips, and nothing at all when the remote gave no
// usable answer (nil). A mutant that reads the tips of a nil answer panics; the
// recover turns that into a failed assertion instead of luck.
func TestHeldTipsOfNoAnswerIsNothing(t *testing.T) {
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("heldTips panicked on a nil answer: %v", r)
			}
		}()
		if got := heldTips(nil); got != nil {
			t.Errorf("no answer: heldTips = %v, want nil", got)
		}
	}()

	a := &remoteAnswer{held: []string{"abc", "def"}, total: 3, complete: true}
	if got := heldTips(a); !reflect.DeepEqual(got, []string{"abc", "def"}) {
		t.Errorf("an answer: heldTips = %v, want the held tips", got)
	}
}
