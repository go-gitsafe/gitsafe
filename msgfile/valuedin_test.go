package msgfile

import "testing"

// valuedIn reads only a one-dash short-option cluster: both sides of its guard.
func TestValuedInReadsOnlyShortClusters(t *testing.T) {
	for _, c := range []struct {
		x, valued string
		letter    byte
		glued     string
	}{
		{"-u", "u", 'u', ""},
		{"-iu", "u", 'u', ""},
		{"-iSx y", "S", 'S', "x y"},
		{"-Eu", "uC", 'u', ""},
		{"-i", "u", 0, ""},
		{"--u", "u", 0, ""},
		{"--unset", "u", 0, ""},
		{"iu", "u", 0, ""},
		{"u", "u", 0, ""},
		{"-", "u", 0, ""},
		{"", "u", 0, ""},
	} {
		l, g := valuedIn(c.x, c.valued)
		if l != c.letter || g != c.glued {
			t.Errorf("valuedIn(%q, %q) = %q, %q; want %q, %q", c.x, c.valued, l, g, c.letter, c.glued)
		}
	}
}
