package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// A line the list reader cannot read is refused by run itself, once, before
// every judge and every escape. Before, judgeBranches returned early under
// GITSAFE_ALLOW_DEFAULT_BRANCH and the GHSA judge skips a remote that is not
// GitHub, so the judges that skip a line they cannot read never saw it and the
// push went through unjudged.
func TestAnUnreadableLineIsRefusedWhateverEscapeIsSet(t *testing.T) {
	lines := map[string]string{
		"three fields":          "refs/heads/x " + pa40a + " refs/heads/feature\n",
		"source with a newline": "refs/heads/a\nb " + pa40a + " refs/heads/feature " + pa40b + "\n",
		"two fields":            pa40a + " " + pa40b + "\n",
	}
	escapes := map[string]string{
		"none":                         "",
		"GITSAFE_ALLOW_DEFAULT_BRANCH": "1",
		"GITSAFE_ALLOW_GHSA":           "1",
		"GITSAFE_ALLOW_BIGBLOB":        "1",
		"GITSAFE_ALLOW_GITLINK":        "1",
		"GITSAFE_ALLOW_ATOMICWRITE":    "1",
		"GITSAFE_ALLOW_BRANCH_DELETE":  "1",
	}
	// Each unreadable line is pushed with no escape set, then with each of the
	// six escapes set alone, to a GitHub and a non-GitHub remote: no escape and
	// no remote may let it through, and the refusal must be the unreadable-line
	// one, not another judge's.
	for lname, refs := range lines {
		for ename, eval := range escapes {
			for _, url := range []string{"https://example.invalid/x/y.git", "https://github.com/x/y.git"} {
				t.Run(lname+"/"+ename+"/"+url, func(t *testing.T) {
					for _, k := range []string{"GITSAFE_ALLOW_DEFAULT_BRANCH", "GITSAFE_ALLOW_GHSA", "GITSAFE_ALLOW_BIGBLOB", "GITSAFE_ALLOW_GITLINK", "GITSAFE_ALLOW_ATOMICWRITE", "GITSAFE_ALLOW_BRANCH_DELETE"} {
						t.Setenv(k, "")
					}
					if ename != "none" {
						t.Setenv(ename, eval)
					}
					var out, errb bytes.Buffer
					code := run([]string{"origin", url}, strings.NewReader(refs), &out, &errb)
					if code != 1 {
						t.Fatalf("exit %d, want 1; stderr:\n%s", code, errb.String())
					}
					if !strings.Contains(errb.String(), "could not be read") {
						t.Errorf("the refusal is not the unreadable-line one:\n%s", errb.String())
					}
				})
			}
		}
	}
}

// What this checks, and no more: a branch deletion whose local ref holds spaces
// reaches judgeBranchDeletes through updatesOf and is refused there. It fails if
// updatesOf drops a spaced line or reads its fields from the wrong end; it does
// not distinguish ParseAll from protect.Parse, which now behave alike.
func TestASpacedLocalRefIsSeenByTheOtherJudges(t *testing.T) {
	t.Setenv("GITSAFE_ALLOW_BRANCH_DELETE", "")
	refs := "a spaced source " + zero40 + " refs/heads/feature " + pa40b + "\n"
	var errb bytes.Buffer
	if code := judgeBranchDeletes([]string{"origin", "https://example.invalid/x/y.git"}, []byte(refs), &errb); code != 1 {
		t.Fatalf("a deletion with a spaced source: exit %d, want 1; stderr:\n%s", code, errb.String())
	}
}

// A ref source holding a newline reaches the hook as several lines. It is
// refused whatever its fragments hold: one with fewer than four fields (the case
// in TestAnUnreadableLineIsRefusedWhateverEscapeIsSet), and one with four or
// more, as a real push of `HEAD^{/w x y z\nre}:refs/heads/g1` writes, because
// its words stand where object names belong and the other judges would hand
// them to git as commits.
func TestANewlineSourceIsRefused(t *testing.T) {
	four := "HEAD^{/w x y z\nre} " + pa40a + " refs/heads/g1 " + pa40b + "\n"
	if code := judgeReadable([]byte(four), &bytes.Buffer{}); code != 1 {
		t.Errorf("a fragment of four words: exit %d, want 1", code)
	}
	short := "HEAD^{/a\nb} " + pa40a + " refs/heads/g1 " + pa40b + "\n"
	if code := judgeReadable([]byte(short), &bytes.Buffer{}); code != 1 {
		t.Errorf("a fragment with one field: exit %d, want 1", code)
	}
}

// A remote ref followed by a tab, a vertical tab or a no-break space was read one
// field off, with a commit id as the remote ref, so a push to main was not seen
// as one. The hook must refuse that line as unreadable.
func TestAWhitespaceShiftedLineIsRefused(t *testing.T) {
	for _, sep := range []string{"\t", "\v", "\u00a0"} {
		in := " x " + pa40a + " refs/heads/main" + sep + pa40b + "\n"
		var errb bytes.Buffer
		if code := judgeReadable([]byte(in), &errb); code != 1 || !strings.Contains(errb.String(), "could not be read") {
			t.Errorf("separator %q: exit %d, want 1 with the unreadable message; stderr:\n%s", sep, code, errb.String())
		}
	}
}

// The refusal above must not reach a list git wrote as it always does: a push
// stopped here is stopped before every other judge, so a judgeReadable that
// refused everything would pass each refusal test while no push ever went up.
func TestAReadableListIsPassedSilently(t *testing.T) {
	zero := "0000000000000000000000000000000000000000"
	sha256 := pa40a + "000000000000000000000000"
	for name, in := range map[string]string{
		"a branch":           "refs/heads/f " + pa40a + " refs/heads/f " + pa40b + "\n",
		"a new tag":          "refs/tags/v1 " + pa40a + " refs/tags/v1 " + zero + "\n",
		"a deletion":         "(delete) " + zero + " refs/heads/old " + pa40b + "\n",
		"sha-256 ids":        "refs/heads/f " + sha256 + " refs/heads/f " + sha256 + "\n",
		"a non-ASCII branch": "refs/heads/café " + pa40a + " refs/heads/café " + pa40b + "\n",
		"two lines":          "refs/heads/a " + pa40a + " refs/heads/a " + pa40b + "\nrefs/heads/b " + pa40b + " refs/heads/b " + pa40a + "\n",
	} {
		var errb bytes.Buffer
		if code := judgeReadable([]byte(in), &errb); code != 0 || errb.Len() != 0 {
			t.Errorf("%s: exit %d, want 0 and nothing on stderr; stderr:\n%s", name, code, errb.String())
		}
	}
}

type partialReader struct {
	data []byte
	read bool
}

func (f *partialReader) Read(p []byte) (int, error) {
	if !f.read {
		f.read = true
		return copy(p, f.data), nil
	}
	return 0, errors.New("pipe broke")
}

// A list that could not be read to its end is refused whatever escape is set:
// what was lost is judged by nothing. The part that did arrive is a good line,
// so the read error is the only thing a judge could stop.
func TestAReadErrorIsRefusedWhateverEscapeIsSet(t *testing.T) {
	good := []byte("refs/tags/v1 " + pa40a + " refs/tags/v1 " + pa40b + "\n")
	keys := []string{"GITSAFE_ALLOW_DEFAULT_BRANCH", "GITSAFE_ALLOW_GHSA", "GITSAFE_ALLOW_BIGBLOB", "GITSAFE_ALLOW_GITLINK", "GITSAFE_ALLOW_ATOMICWRITE", "GITSAFE_ALLOW_BRANCH_DELETE"}
	for _, set := range append([]string{""}, keys...) {
		t.Run("escape="+set, func(t *testing.T) {
			for _, k := range keys {
				t.Setenv(k, "")
			}
			if set != "" {
				t.Setenv(set, "1")
			}
			var out, errb bytes.Buffer
			code := run([]string{"origin", "https://github.com/x/y.git"}, &partialReader{data: good}, &out, &errb)
			if code != 1 || !strings.Contains(errb.String(), "could not be read") {
				t.Fatalf("exit %d, want 1 with the unreadable message; stderr:\n%s", code, errb.String())
			}
		})
	}
}
