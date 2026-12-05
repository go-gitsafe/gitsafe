package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The older judges' tests know nothing of budgetgate: it is stubbed for them,
// and judgeBudgetgate is tested directly below.
func TestMain(m *testing.M) {
	// nor of the network: the GHSA judge asks the remote for its tips, stubbed
	// to "unknown" (the whole history is scanned) except where a test says so.
	remoteTips = func(string) []string { return nil }
	judgeBudget = func([]string, []byte, io.Writer, io.Writer) int {
		return 0
	}
	os.Exit(m.Run())
}

const zero = "0000000000000000000000000000000000000000"
const abc = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

var refLine = []byte("refs/heads/x " + abc + " refs/heads/x " + zero + "\n")

// fake writes a script that records its arguments, stdin and the waiver, then
// exits with code.
func fake(t *testing.T, code string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "budgetgate"), filepath.Join(dir, "log")
	script := "#!/bin/sh\n{ echo \"args=$*\"; echo \"skip=$BUDGETGATE_SKIP\"; cat; } > '" + log + "'\nexit " + code + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func use(t *testing.T, bin string, err error) {
	t.Helper()
	old := budgetgateLookup
	budgetgateLookup = func(string) (string, error) { return bin, err }
	t.Cleanup(func() { budgetgateLookup = old })
}

func TestBudgetgateAllowsAndReceivesTheSameRefs(t *testing.T) {
	bin, log := fake(t, "0")
	use(t, bin, nil)
	t.Setenv("BUDGETGATE_SKIP", "")
	var out, errb bytes.Buffer
	if c := judgeBudgetgate([]string{"origin", "https://github.com/o/r.git"}, refLine, &out, &errb); c != 0 {
		t.Fatalf("exit %d: %s", c, errb.String())
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "args=pre-push origin https://github.com/o/r.git") || !strings.Contains(string(b), string(refLine)) {
		t.Fatalf("budgetgate saw %q", b)
	}
}

func TestBudgetgateRefusalRefusesThePush(t *testing.T) {
	bin, _ := fake(t, "1")
	use(t, bin, nil)
	var out, errb bytes.Buffer
	if c := judgeBudgetgate([]string{"origin", "u"}, refLine, &out, &errb); c != 1 {
		t.Fatalf("exit %d, want 1", c)
	}
	if !strings.Contains(errb.String(), "refusing to push") {
		t.Fatalf("no refusal said: %q", errb.String())
	}
}

func TestBudgetgateMissingBinaryRefuses(t *testing.T) {
	use(t, "", errors.New("not found"))
	var out, errb bytes.Buffer
	if c := judgeBudgetgate([]string{"origin", "u"}, refLine, &out, &errb); c != 1 {
		t.Fatalf("a missing binary passed: exit %d", c)
	}
	if !strings.Contains(errb.String(), "not installed") {
		t.Fatalf("reason not said: %q", errb.String())
	}
}

func TestBudgetgateUnreadableBinaryRefuses(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "budgetgate")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil { // not executable
		t.Fatal(err)
	}
	use(t, bin, nil)
	var out, errb bytes.Buffer
	if c := judgeBudgetgate([]string{"origin", "u"}, refLine, &out, &errb); c != 1 {
		t.Fatalf("a binary that cannot run passed: exit %d", c)
	}
}

func TestBudgetgateWaiverTravelsInTheEnvironment(t *testing.T) {
	bin, log := fake(t, "0")
	use(t, bin, nil)
	t.Setenv("BUDGETGATE_SKIP", "the outage is real")
	var out, errb bytes.Buffer
	if c := judgeBudgetgate([]string{"origin", "u"}, refLine, &out, &errb); c != 0 {
		t.Fatalf("exit %d", c)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "skip=the outage is real") {
		t.Fatalf("waiver not passed on: %q", b)
	}
}

func TestBudgetgateNothingToJudgeWithoutArgs(t *testing.T) {
	use(t, "", errors.New("must not be looked up"))
	var out, errb bytes.Buffer
	if c := judgeBudgetgate(nil, nil, &out, &errb); c != 0 {
		t.Fatalf("exit %d", c)
	}
}

func TestRunRefusesWhenBudgetgateIsMissingAndPassesWhenItAllows(t *testing.T) {
	old := judgeBudget
	judgeBudget = judgeBudgetgate
	t.Cleanup(func() { judgeBudget = old })
	args := []string{"origin", "https://github.com/o/r.git"}

	use(t, "", errors.New("not found"))
	var out, errb bytes.Buffer
	if c := run(args, strings.NewReader(""), &out, &errb); c == 0 {
		t.Fatalf("run passed with budgetgate missing: %s", errb.String())
	}

	bin, _ := fake(t, "0")
	use(t, bin, nil)
	errb.Reset()
	if c := run(args, strings.NewReader(""), &out, &errb); c != 0 {
		t.Fatalf("run refused with budgetgate allowing: %s", errb.String())
	}
}
