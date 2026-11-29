package ghbudget

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A call that cannot be encoded (a year outside 0..9999) is an error and leaves
// no file behind.
func TestAppendCallEncodeError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "calls.jsonl")
	err := appendCall(p, Call{Reading: Reading{Reset: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}})
	if err == nil {
		t.Fatal("want an encoding error")
	}
	if _, serr := os.Lstat(p); !errors.Is(serr, fs.ErrNotExist) {
		t.Fatalf("no file expected, got %v", serr)
	}
}

// The error of a failed open is the real one, not a follow-on from a nil file.
func TestAppendCallOpenError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions are not enforced here")
	}
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := appendCall(filepath.Join(dir, "calls.jsonl"), Call{})
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("want a permission error, got %v", err)
	}
}

// A path whose parent is a file fails with the open's own error.
func TestAppendCallParentIsFile(t *testing.T) {
	d := t.TempDir()
	parent := filepath.Join(d, "f")
	if err := os.WriteFile(parent, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appendCall(filepath.Join(parent, "x", "calls.jsonl"), Call{}); err == nil {
		t.Fatal("want an error")
	}
}

// tail refuses a directory with os.ErrInvalid, and asks nothing of a path when
// no bytes may be read from it.
func TestTailRefusals(t *testing.T) {
	d := t.TempDir()
	if _, err := tail(d, 10); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("directory: want ErrInvalid, got %v", err)
	}
	b, err := tail(d, 0)
	if b != nil || err != nil {
		t.Fatalf("n=0 must not touch the path: %q %v", b, err)
	}
	b, err = tail(d, -1)
	if b != nil || err != nil {
		t.Fatalf("n<0 must not touch the path: %q %v", b, err)
	}
}

// When the current file alone fills the byte bound, the rotated path is not
// opened at all (here it is a directory that would be refused).
func TestReadLedgerBoundSpentOnCurrent(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "calls.jsonl")
	line := `{"at":"2026-11-29T10:00:00Z","method":"GET","route":"/r","status":200}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p+".1", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLedger(p, time.Time{}, int64(len(line))); err != nil {
		t.Fatalf("rotated path must not be read: %v", err)
	}
}

// Negative inputs to FleetSpend clamp to zero spend, as past resets do.
func TestFleetSpendClamps(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	soon := now.Add(30 * time.Minute)
	for name, got := range map[string]int64{
		"negative used": FleetSpend(-5, soon, now, 10*time.Minute),
		"zero used":     FleetSpend(0, soon, now, 10*time.Minute),
		"negative job":  FleetSpend(100, soon, now, -time.Minute),
		"zero job":      FleetSpend(100, soon, now, 0),
		"reset now":     FleetSpend(100, now, now, time.Minute),
		"reset past":    FleetSpend(100, now.Add(-time.Minute), now, time.Minute),
	} {
		if got != 0 {
			t.Errorf("%s: want 0, got %d", name, got)
		}
	}
}
