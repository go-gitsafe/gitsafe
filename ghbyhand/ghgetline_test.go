package ghbyhand

import "testing"

func TestGhgetLineIsExact(t *testing.T) {
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{"gh", "api", "repos/o/r/pulls/1"}, "ghget repos/o/r/pulls/1 [--field a.b.c]"},
		{[]string{"gh", "api", "repos/o/r/pulls", "--paginate"}, "ghget repos/o/r/pulls --paginate [--field a.b.c]"},
		{[]string{"gh", "api", "repos/o/r", "--jq", ".owner.login"}, "ghget repos/o/r --field owner.login"},
		{[]string{"gh", "api", "repos/o/r", "--jq='.state'"}, "ghget repos/o/r --field state"},
		{[]string{"gh", "api", "repos/o/r", "--jq", "."},
			"ghget repos/o/r (then filter the JSON with a Go program: ghget has no jq)"},
		{[]string{"gh", "api", "repos/o/r", "--jq", "a.b"},
			"ghget repos/o/r (then filter the JSON with a Go program: ghget has no jq)"},
		{[]string{"gh", "api", "repos/o/r/pulls", "-q", ".[] | .number"},
			"ghget repos/o/r/pulls (then filter the JSON with a Go program: ghget has no jq)"},
	} {
		if got := ghgetLine(c.words[2], c.words); got != c.want {
			t.Errorf("%v: %q, want %q", c.words, got, c.want)
		}
	}
}
