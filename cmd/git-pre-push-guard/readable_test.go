package main

import (
	"bytes"
	"strings"
	"testing"
)

// A line the list reader cannot read is refused by run itself, once, before
// every judge and every escape. Before, judgeBranches returned early under
// GITSAFE_ALLOW_DEFAULT_BRANCH and the GHSA judge skips a remote that is not
// GitHub, so the judges that read with protect.Parse (which skips such a line)
// never saw it and the push went through unjudged.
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
	}
	// Each of the four judges that read with Parse is reached with its own
	// escape unset and every other one set, so the line is the only thing a
	// judge could stop.
	for lname, refs := range lines {
		for ename, eval := range escapes {
			for _, url := range []string{"https://example.invalid/x/y.git", "https://github.com/x/y.git"} {
				t.Run(lname+"/"+ename+"/"+url, func(t *testing.T) {
					for _, k := range []string{"GITSAFE_ALLOW_DEFAULT_BRANCH", "GITSAFE_ALLOW_GHSA", "GITSAFE_ALLOW_BIGBLOB", "GITSAFE_ALLOW_GITLINK", "GITSAFE_ALLOW_ATOMICWRITE"} {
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

// The judges that read the list through updatesOf now read it with ParseAll,
// so a spaced local ref is an update they look at, not a line they skip.
func TestASpacedLocalRefIsSeenByTheOtherJudges(t *testing.T) {
	refs := "HEAD@{0 seconds ago} " + pa40a + " refs/heads/feature " + pa40b + "\n"
	ups := updatesOf([]byte(refs))
	if len(ups) != 1 {
		t.Fatalf("updatesOf read %d updates from a spaced line, want 1", len(ups))
	}
}
