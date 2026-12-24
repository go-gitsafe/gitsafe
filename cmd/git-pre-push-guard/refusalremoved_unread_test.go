package main

import (
	"strings"
	"testing"
)

// A ref list this judge cannot read, or one whose object names are not object
// names, is refused: the names end up in git's argument list.
func TestARefListThatCannotBeReadIsRefusedByTheRemovalJudge(t *testing.T) {
	for name, refs := range map[string]string{
		"three fields":    "refs/heads/topic aaaa refs/heads/topic\n",
		"not hexadecimal": "refs/heads/topic " + strings.Repeat("z", 40) + " refs/heads/topic " + strings.Repeat("0", 40) + "\n",
		"an option":       "refs/heads/topic --output=x refs/heads/topic " + strings.Repeat("0", 40) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			rrRepo(t)
			rrAgent(t)
			code, said := rrJudgeRefs(t, refs)
			if code != 1 || !strings.Contains(said, "could not be read") {
				t.Fatalf("code = %d, want a refusal saying the list could not be read; stderr:\n%s", code, said)
			}
		})
	}
}

// A tip the remote advertises that git cannot use to cut the log (here, one that
// vanished from this repository) makes the second read fail; that is a refusal naming the ref, not a
// pass with the candidate dropped.
func TestAFailedSecondReadIsRefusedNotPassed(t *testing.T) {
	work, _ := rrRepo(t)
	rrTrailerCommit(t, work)
	blob := strings.Repeat("b", 40) // an object this repository does not have
	saved := askRemote
	t.Cleanup(func() { askRemote = saved })
	askRemote = func(string) *remoteAnswer { return &remoteAnswer{held: []string{blob}, total: 1, complete: true} }
	code, said := rrPushNew(t)
	if code != 1 || !strings.Contains(said, "could not read") {
		t.Fatalf("code = %d, want a refusal naming what could not be read; stderr:\n%s", code, said)
	}
}
