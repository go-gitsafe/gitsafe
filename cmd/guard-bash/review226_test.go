package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/go-gitsafe/gitsafe/cloneroot/rows"
)

// The review of #226 measured a 32 KiB command (a `for` loop plus eight
// 4096-byte brace words) that printed nothing and was killed at the hook's 10 s
// limit, 1941 MiB per word. The bomb is run in a child under GOMEMLIMIT and,
// where the platform has it, `ulimit -v`, never against the host's memory; a
// guard that builds the expansion is killed by the limit or the deadline and
// prints no deny, which fails this test.
func TestBraceBombIsRefusedUnderMemoryLimit(t *testing.T) {
	bin := buildGuard(t)
	heavy := "{" + strings.Repeat(",", 255) + "}" + strings.Repeat("{", 4096-257)
	cmd := `for i in 1 2 3; do echo "$i"; done; : ` + strings.Repeat(heavy+" ", 8)
	ev, err := json.Marshal(map[string]any{"cwd": "/var/log", "tool_input": map[string]any{"command": cmd}})
	if err != nil {
		t.Fatal(err)
	}

	// 3 GB of address space is far above what the guard needs and below what
	// the unbounded expansion asks for in eight words.
	const limitKB = "3000000"
	args := []string{"-c", `ulimit -v ` + limitKB + ` && exec "$0"`, bin}
	applied := "applied"
	if err := exec.Command("sh", "-c", "ulimit -v "+limitKB).Run(); err != nil {
		// macOS refuses RLIMIT_AS (measured: "setrlimit failed: invalid argument").
		t.Logf("ulimit -v unavailable here (%v): GOMEMLIMIT and the 10 s deadline only", err)
		args = []string{"-c", `exec "$0"`, bin}
		applied = "NOT applied (unsupported here)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "sh", args...)
	c.Stdin = bytes.NewReader(ev)
	c.Env = append(os.Environ(), "HOME="+rows.Home, "GOMEMLIMIT=256MiB")
	var out bytes.Buffer
	c.Stdout = &out
	runErr := c.Run()
	t.Logf("command %d bytes, GOMEMLIMIT=256MiB, ulimit -v %s KB %s: output %d bytes, exit err=%v", len(cmd), limitKB, applied, out.Len(), runErr)
	if runErr != nil {
		t.Fatalf("the guard did not exit 0 within 10 s under the limits: %v", runErr)
	}
	var d decision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("no decision printed: %v (%q)", err, out.String())
	}
	if d.HookSpecificOutput.PermissionDecision != "deny" || !strings.Contains(d.HookSpecificOutput.PermissionDecisionReason, "brace expansion is too large") {
		t.Fatalf("not refused as an oversized brace word: %+v", d.HookSpecificOutput)
	}
}

// run's fail-open on input it cannot read is DELIBERATE (the comment on run): a
// payload whose cwd is a number decodes the command and fails the type, and
// gets NO opinion from any rule, the clone-root one included. This holds the
// behaviour so that changing it is a decision, not an accident
// (mutsweep main.go:95).
func TestPayloadWithWrongTypeGetsNoOpinion(t *testing.T) {
	t.Setenv("HOME", rows.Home)
	cmd := "ls -d " + rows.Home + "/Documents/VCS/GIT/localhost/go-zpkg-*"
	for name, payload := range map[string]string{
		"cwd string": `{"cwd":"/var/log","tool_input":{"command":` + jsonString(cmd) + `}}`,
		"cwd number": `{"cwd":5,"tool_input":{"command":` + jsonString(cmd) + `}}`,
	} {
		var out bytes.Buffer
		if code := run(strings.NewReader(payload), &out); code != 0 {
			t.Errorf("%s: exit %d", name, code)
		}
		denied := strings.Contains(out.String(), `"deny"`)
		if denied != (name == "cwd string") {
			t.Errorf("%s: denied=%v, output %q", name, denied, out.String())
		}
	}
}

// A read that fails after delivering a refusable payload is no opinion either
// (mutsweep main.go:91): the bytes read so far are not trusted.
func TestReadErrorGetsNoOpinion(t *testing.T) {
	t.Setenv("HOME", rows.Home)
	cmd := "ls -d " + rows.Home + "/Documents/VCS/GIT/localhost/go-zpkg-*"
	payload := `{"cwd":"/var/log","tool_input":{"command":` + jsonString(cmd) + `}}`
	r := io.MultiReader(strings.NewReader(payload), errReader{})
	var out bytes.Buffer
	if code := run(r, &out); code != 0 || out.Len() != 0 {
		t.Errorf("exit %d, output %q", code, out.String())
	}
	// Control: the same bytes with no error are refused.
	out.Reset()
	run(strings.NewReader(payload), &out)
	if !strings.Contains(out.String(), `"deny"`) {
		t.Errorf("control not refused: %q", out.String())
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
