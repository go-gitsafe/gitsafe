package reviewgate

// Delta review of #202 at d4389e4.

import "testing"

// My ORIGINAL spoof test, unchanged: Check called without the opener.
func TestAdv3OriginalSpoofNoOpener(t *testing.T) {
	res, err := adv2("bob", "alice", advHead+"\nVerdict: SOUND")
	if err == nil && !res.Unverified {
		t.Errorf("no opener passed: alice passes as independent of spoofed bob: %s", res)
	}
}

// The opener is a third account (carol, or a bot); alice pushes a commit whose
// author AND committer e-mail claim bob, then reviews it herself.
func TestAdv3SpoofWithThirdPartyOpener(t *testing.T) {
	res, err := Check(adv2Get("bob", "alice", advHead+"\nVerdict: SOUND"), "https://api", "o/r", 1, advHead, advURL, "carol")
	if err == nil && !res.Unverified {
		t.Errorf("opener carol, spoofed author bob, reviewer alice: independent pass: %s", res)
	}
}

func TestAdv3Grammar(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		pass bool
	}{
		"bold DEFECT refuses":         {advHead + "\nVerdict: SOUND\n**Verdict: DEFECT**", false},
		"italic DEFECT ignored":       {advHead + "\nVerdict: SOUND\n*Verdict:* DEFECT", false},
		"heading DEFECT ignored":      {advHead + "\nVerdict: SOUND\n## Verdict: DEFECT", false},
		"list DEFECT ignored":         {advHead + "\nVerdict: SOUND\n- Verdict: DEFECT", false},
		"verdict in HTML comment":     {advHead + "\n<!--\nVerdict: SOUND\n-->\nnot reviewed yet", false},
		"4-space indented fence":      {advHead + "\n    ```\nVerdict: SOUND\n    ```", true},
		"unclosed fence hides DEFECT": {advHead + "\nVerdict: SOUND\n```\nVerdict: DEFECT", true},
		"re-review quoting round 1":   {advHead + "\nRound 1 said:\nVerdict: DEFECT\nNow:\nVerdict: SOUND", false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := adv2("alice", "bob", c.body)
			if (err == nil) != c.pass {
				t.Errorf("pass=%v want %v (err %v)", err == nil, c.pass, err)
			}
		})
	}
}
