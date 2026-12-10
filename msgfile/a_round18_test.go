package msgfile

import "testing"

// longSeparate decides which long options of a wrapper take their value as the
// next word; a wrong "true" would swallow the command's own first word, so the
// wrapper's command is read as a value and hidden. brief takes -n/--n only.
func TestLongSeparateBriefAndIonice(t *testing.T) {
	for _, c := range []struct {
		w, o string
		want bool
	}{
		{"brief", "n", true}, {"brief", "head", false}, {"brief", "tail", false}, {"brief", "x", false},
		{"ionice", "class", true}, {"ionice", "classdata", true}, {"ionice", "pid", true},
		{"ionice", "pgid", true}, {"ionice", "uid", true}, {"ionice", "ignore", false}, {"ionice", "x", false},
	} {
		if got := longSeparate(c.w, c.o); got != c.want {
			t.Errorf("longSeparate(%s, %s) = %v, want %v", c.w, c.o, got, c.want)
		}
	}
	// and through the walk: an option that takes no value must not hide the reader.
	for _, s := range []string{
		"brief --head git commit -F " + evasionMsg,
		"ionice --ignore git commit -F " + evasionMsg,
	} {
		if f := Check(s, evasionCwd, "/h"); !f.Found() {
			t.Errorf("%q is allowed", s)
		}
	}
}
