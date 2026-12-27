package shellcmd

import (
	"strings"
	"testing"
	"time"
)

// caseInCode is the definition caseFinder must agree with: it reads s[from:to]
// again at every call.
func caseInCode(s string, cls []byte, from, to int) bool {
	for pos := from; pos < to; {
		m := caseWord.FindStringSubmatchIndex(s[pos:to])
		if m == nil {
			return false
		}
		start := pos + m[3]
		if cls[start] == ClassCode {
			return true
		}
		pos = start + 1
	}
	return false
}

// sameAnswers asks caseFinder and caseInCode the same questions about s, at
// every ) and from every $ before it, and compares. It stops at the first ) one of
// them says yes to, as Classify does.
func sameAnswers(t *testing.T, s string, cls []byte) {
	t.Helper()
	var opens []int
	find := caseFinder()
	for to := range len(s) {
		switch s[to] {
		case '$':
			opens = append(opens, to)
		case ')':
			found := false
			for _, from := range opens {
				got, want := find(s, cls, from, to), caseInCode(s, cls, from, to)
				if got != want {
					t.Fatalf("%q[%d:%d]: %v, want %v", s, from, to, got, want)
				}
				found = found || want
			}
			if found {
				return
			}
		}
	}
}

func TestCaseFinderAgrees(t *testing.T) {
	for _, s := range []string{
		"$(a)",
		"$(case)",
		"$( case)",
		"$(xcase )",
		"$(case x in x) $(y) ;; esac)",
		"case x $(a) $(b $(c) case ) $(d)",
		"$(a $(b) case $(c) )",
		"$('case x' $(a) \"$(case x)\" )",
		"$(case case case) $(a)",
		"$(a) case\n$(b)",
		"$(case) $(a) )",
	} {
		sameAnswers(t, s, Classify(s))
	}
}

func FuzzCaseFinder(f *testing.F) {
	f.Add("$( case x $(a) 'case y' )")
	f.Add("case $(x) \"$(case)\"")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 400 {
			return
		}
		sameAnswers(t, s, Classify(s))
	})
}

// A line of nested $( … ) is read once, not once per level: this took about ten
// seconds when each ) searched its whole $( … ) again.
func TestNestedSubstitutionsAreReadOnce(t *testing.T) {
	const levels = 16 << 10
	s := strings.Repeat("$(", levels) + strings.Repeat(")", levels)
	begin := time.Now()
	Classify(s)
	if took := time.Since(begin); took > 3*time.Second {
		t.Errorf("%d levels took %v", levels, took)
	}
}
