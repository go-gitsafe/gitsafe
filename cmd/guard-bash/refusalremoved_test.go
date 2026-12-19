package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ⛔ gitsafe#235: a `Refusal-Removed:` trailer waives mutsweep's gate and only a
// human writes it. ownerlisten#1 wrote it through `git commit -F <file>`: the
// file is read from the directory the payload says the command runs in, and the
// refusal names the way out. There is no escape, so even the escape variable of a
// neighbouring rule changes nothing.
func TestARefusalRemovedTrailerInAMessageFileIsDenied(t *testing.T) {
	// A durable directory (the package's own), not t.TempDir(): a commit under
	// the volatile temp root is refused by another rule first.
	dir, err := os.MkdirTemp(".", "rr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.Abs(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "msg.txt"), []byte("fix\n\nRefusal-Removed: the guard was wrong\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		"git commit -F msg.txt",
		"GITSAFE_ALLOW_AMEND_MERGED=1 git commit --amend -F msg.txt",
		"git commit -m x --trailer 'Refusal-Removed: x'",
	} {
		out, _ := drive(t, `{"cwd":`+jsonString(dir)+`,"tool_input":{"command":`+jsonString(cmd)+`}}`)
		var d decision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("not the JSON the harness expects: %v\n%s", err, out)
		}
		if d.HookSpecificOutput.PermissionDecision != "deny" {
			t.Fatalf("%q: decision = %q, want deny", cmd, d.HookSpecificOutput.PermissionDecision)
		}
		reason := d.HookSpecificOutput.PermissionDecisionReason
		for _, want := range []string{"Refusal-Removed", "NO escape", "keep the original refusal", "mutate#90"} {
			if !strings.Contains(reason, want) {
				t.Errorf("%q: the reason does not mention %q:\n%s", cmd, want, reason)
			}
		}
	}
	// The same command without the trailer is not this rule's.
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := drive(t, `{"cwd":`+jsonString(dir)+`,"tool_input":{"command":"git commit -F ok.txt"}}`)
	if strings.Contains(out, "Refusal-Removed") {
		t.Errorf("a clean message was refused for the trailer:\n%s", out)
	}
}
