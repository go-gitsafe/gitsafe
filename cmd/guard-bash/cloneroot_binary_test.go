package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/cloneroot/rows"
)

// buildGuard compiles the real guard-bash once for the test that follows.
func buildGuard(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "guard-bash")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// decide runs the built binary the way the harness does: the event on stdin,
// the same fields the hook sends (cwd included), and returns what it printed.
func decide(t *testing.T, bin, cmd, cwd string) (decision string, reason string) {
	t.Helper()
	ev, err := json.Marshal(map[string]any{
		"session_id":      "s",
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"cwd":             cwd,
		"tool_input":      map[string]any{"command": cmd},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(bin)
	c.Stdin = bytes.NewReader(ev)
	c.Env = append(os.Environ(), "HOME="+rows.Home)
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Run(); err != nil {
		t.Fatalf("guard-bash: %v", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", ""
	}
	var d decision2
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("not the JSON the harness expects: %v\n%s", err, out.String())
	}
	return d.HookSpecificOutput.PermissionDecision, d.HookSpecificOutput.PermissionDecisionReason
}

type decision2 = decision

// Every spelling the reviews of #226 found is denied by the built binary, from
// the payload's own cwd, with the clone-root advice; every lookalike passes it.
func TestBuiltBinaryDecidesEachSpelling(t *testing.T) {
	bin := buildGuard(t)
	for _, c := range rows.Refused {
		t.Run("deny "+c.Name, func(t *testing.T) {
			d, reason := decide(t, bin, c.Cmd, c.Cwd)
			if d != "deny" || !strings.Contains(reason, "clone root") {
				t.Fatalf("decision %q (cwd %q) for %q:\n%s", d, c.Cwd, c.Cmd, reason)
			}
		})
	}
	for _, c := range rows.Allowed {
		t.Run("allow "+c.Name, func(t *testing.T) {
			d, reason := decide(t, bin, c.Cmd, c.Cwd)
			if strings.Contains(reason, "clone root") {
				t.Fatalf("decision %q (cwd %q) for %q:\n%s", d, c.Cwd, c.Cmd, reason)
			}
		})
	}
}
