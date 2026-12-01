package reviewgate

// Delta review of #202 at d4389e4.

import "testing"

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
