package shellcmd

import "testing"

// This file sorts first so that its test runs before any other: without the
// guard it covers, nextCase panics, and a panic in another test would end the
// run before this one could say which guard is missing.

func TestNextCase(t *testing.T) {
	for _, c := range []struct {
		s, class string
		found    bool
		read     int
	}{
		{"echo a", "cccccc", false, 0},
		{"a case b", "cccccccc", true, 3},
		{"a case b", "ccsssscc", false, 3},
		{"case case", "sssscccccc", true, 6},
	} {
		read := 0
		found := func() bool {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q: panic: %v", c.s, r)
				}
			}()
			return nextCase(c.s, []byte(c.class), &read, len(c.s))
		}()
		if found != c.found || read != c.read {
			t.Errorf("%q as %s: %v, read %d; want %v, read %d", c.s, c.class, found, read, c.found, c.read)
		}
	}
}
