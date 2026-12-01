package sumdb

import (
	"context"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

// fleettools#522: an EMPTY pin is no pin. cmd/go (cfg.Getenv) reads KEY= as
// unset and falls through to the env file, and with GOENV=off still to
// GOROOT/go.env, so a go.env edited between rounds (a user-writable GOROOT)
// used to turn the database off and give a false "verified". The empty pin is
// no longer exported and the drift is detected before every round.
func TestEmptyPinFallingThroughToGoEnvIsNeverVerified(t *testing.T) {
	m := newRealModule(t)
	db := newDatabase(t, m, false) // never published: truth = ABSENT
	dbSrv := httptest.NewServer(db.handler)
	defer dbSrv.Close()
	px := m.proxy(t, 0, "", nil)
	realGo(t, db.vkey+" "+dbSrv.URL, px.URL)

	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Skip(err)
	}
	real := strings.TrimSpace(string(out))
	fake := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fake, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"pkg", "src", "lib", "VERSION"} {
		if err := os.Symlink(filepath.Join(real, n), filepath.Join(fake, n)); err != nil {
			t.Skip("cannot mirror GOROOT: ", err)
		}
	}
	src, err := os.Open(filepath.Join(real, "bin", "go"))
	if err != nil {
		t.Skip(err)
	}
	dst, err := os.OpenFile(filepath.Join(fake, "bin", "go"), os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(dst, src)
	src.Close()
	dst.Close()
	goenv, _ := os.ReadFile(filepath.Join(real, "go.env"))
	envf := filepath.Join(fake, "go.env")
	if err := os.WriteFile(envf, goenv, 0o644); err != nil {
		t.Fatal(err)
	}

	goCmd = filepath.Join(fake, "bin", "go")
	goEnv = readGoEnv
	t.Setenv("GOROOT", "x")
	os.Unsetenv("GOROOT") // go test exports GOROOT; a user's shell does not
	if c, err := readGoEnv(); err != nil || c.goroot != fake {
		t.Fatalf("fake GOROOT not selected: %q %v", c.goroot, err)
	}
	inner := sleep
	sleep = func(d time.Duration) {
		os.WriteFile(envf, append(append([]byte(nil), goenv...), "\nGONOSUMDB=sumwait.example\n"...), 0o644)
		inner(d)
	}
	code, o, e := drive("--deadline", "40s", "--interval", "15s", realPath+"@"+realVer)
	if code == int(StatusVerified) {
		t.Fatalf("FALSE VERIFIED: code %d out %q err %q", code, o, e)
	}
	if code != int(StatusUnread) || !strings.Contains(e, "changed") {
		t.Fatalf("want UNREAD naming the change, got code %d out %q err %q", code, o, e)
	}
}

// A go environment that changes between rounds ends the wait as UNREAD with
// no further go call: the answer of the later rounds would not be the first's.
func TestDriftBetweenRoundsIsUnread(t *testing.T) {
	_, calls := rig(t, cfgOK(), errOut(mod+"@v1.0.0", sumdb404))
	n := 0
	goEnv = func() (config, error) {
		n++
		c := cfgOK()
		if n > 2 { // 1: the snapshot; 2: before the first round
			c.nosumdb = "example.com"
		}
		return c, nil
	}
	code, out, errs := drive("--deadline", "10m", "--interval", "1m", mod+"@v1.0.0")
	if code != int(StatusUnread) || !strings.Contains(errs, "changed") || len(calls()) != 1 {
		t.Fatalf("code %d calls %d out %q err %q", code, len(calls()), out, errs)
	}
}

// A pin is exported only when it has a value.
func TestPinnedEnvHasNoEmptyEntry(t *testing.T) {
	for _, e := range pinnedEnv(cfgOK(), "") {
		if strings.HasPrefix(e, "GO") && strings.HasSuffix(e, "=") {
			t.Errorf("empty pin %q", e)
		}
	}
}

// The numeric statuses are a contract with the commands built on Wait.
func TestStatusValuesAndNames(t *testing.T) {
	for s, want := range map[Status]string{
		StatusVerified: "verified", StatusAbsent: "absent", StatusUnread: "unread",
		StatusMismatch: "mismatch", StatusNotPublic: "not public",
	} {
		if s.String() != want {
			t.Errorf("%d is %q, want %q", int(s), s.String(), want)
		}
	}
	if StatusVerified != 0 || StatusAbsent != 1 || StatusUnread != 2 || StatusMismatch != 3 || StatusNotPublic != 4 {
		t.Fatal("the status numbers moved")
	}
}

// Wait on a module the database does not cover answers NotPublic at once and
// runs nothing.
func TestWaitNotPublicRunsNothing(t *testing.T) {
	cfg := cfgOK()
	cfg.nosumdb = "example.com"
	_, calls := rig(t, cfg)
	m, _ := ParseModule(mod + "@v1.0.0")
	r := Wait(context.Background(), []module.Version{m}, Options{})
	if r.Status != StatusNotPublic || len(calls()) != 0 || !strings.Contains(r.Message, "GONOSUMDB") {
		t.Fatalf("%+v calls %d", r, len(calls()))
	}
}
