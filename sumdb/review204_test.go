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

// Review #204 finding: the drift check runs BEFORE the go call and the answer
// "verified" is trusted without a check AFTER it. A go.env that changes between
// drifted() and the go call (same round) is the #522 false VERIFIED again.
func TestReview204DriftWindowInsideARound(t *testing.T) {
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
	t.Setenv("GOROOT", "x")
	os.Unsetenv("GOROOT")
	n := 0
	goEnv = func() (config, error) {
		c, err := readGoEnv()
		n++
		if n == 2 { // the drift check of round 1 has just read an unchanged file
			os.WriteFile(envf, append(append([]byte(nil), goenv...), "\nGONOSUMDB=sumwait.example\n"...), 0o644)
		}
		return c, err
	}
	code, o, e := drive("--deadline", "40s", "--interval", "15s", realPath+"@"+realVer)
	t.Logf("code %d out %q msg %q", code, o, e)
	if code == int(StatusVerified) {
		t.Fatalf("FALSE VERIFIED inside one round: code %d out %q", code, o)
	}
}

// Review #204 finding: `go env` (snapshot and every drift check) runs with no
// context and no timeout, so the documented hard end (deadline + killMargin +
// waitDelay) and a cancelled ctx do not bound the run.
func TestReview204GoEnvIsNotBoundedByCtx(t *testing.T) {
	dir := t.TempDir()
	slow := filepath.Join(dir, "go")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old, oldT := goCmd, goEnvTimeout
	goCmd, goEnvTimeout = slow, 300*time.Millisecond
	defer func() { goCmd, goEnvTimeout = old, oldT }()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	r := Wait(ctx, []module.Version{{Path: "example.com/m", Version: "v1.0.0"}}, Options{Deadline: time.Second})
	el := time.Since(start)
	t.Logf("status %s after %s: %s", r.Status, el, r.Message)
	if el > 2*time.Second {
		t.Fatalf("Wait outlived its ctx (200ms) and its deadline (1s): %s", el)
	}
}

func TestReview204GoEnvTimeoutSaysSo(t *testing.T) {
	slow := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old, oldT := goCmd, goEnvTimeout
	goCmd, goEnvTimeout = slow, 200*time.Millisecond
	defer func() { goCmd, goEnvTimeout = old, oldT }()
	if _, err := readGoEnv(); err == nil || !strings.Contains(err.Error(), "cut after") {
		t.Fatalf("err %v", err)
	}
}

func TestReview204PreflightUnreadEnvironmentIsNotAPass(t *testing.T) {
	rig(t, cfgOK())
	goEnv = func() (config, error) { return config{}, os.ErrPermission }
	r := Preflight(rigCtx, []module.Version{{Path: "github.com/o/r", Version: "v1.0.0"}})
	if r.Status != StatusUnread || !strings.Contains(r.Message, "cannot read the go environment") {
		t.Fatalf("%s %q", r.Status, r.Message)
	}
}

func TestReview204NoDurableDirectoryIsUnread(t *testing.T) {
	rig(t, cfgOK(), verifiedOut(mod+"@v1.0.0"))
	cacheDir = func() (string, error) { return "", os.ErrNotExist }
	code, _, msg := drive(mod + "@v1.0.0")
	if code != int(StatusUnread) || !strings.Contains(msg, "no durable directory") {
		t.Fatalf("code %d msg %q", code, msg)
	}
}

// Review #204 finding: the exported Wait does not validate its modules; a
// Path starting with '-' reaches the go argv as a flag.
func TestReview204WaitDoesNotValidateModules(t *testing.T) {
	_, calls := rig(t, cfgOK(), step{Exit: 2, Stderr: "flag provided but not defined"})
	for _, p := range []string{"-modfile=/tmp/x", "-foo.com/x"} {
		r := Wait(rigCtx, []module.Version{{Path: p, Version: "v1.0.0"}}, Options{Deadline: 20 * time.Second})
		if r.Status == StatusVerified {
			t.Fatalf("%s: verified", p)
		}
	}
	if c := calls(); len(c) != 0 {
		t.Fatalf("an unvalidated path reached the go argv: %q", c[0].Args)
	}
}

// A module that passes validation is still put after "--", so no path can be a flag.
func TestReview204ArgvEndsFlagsBeforeTheModule(t *testing.T) {
	_, calls := rig(t, cfgOK(), verifiedOut(mod+"@v1.0.0"))
	if code, out, _ := drive(mod + "@v1.0.0"); code != 0 {
		t.Fatalf("code %d out %q", code, out)
	}
	c := calls()
	if len(c) != 1 || len(c[0].Args) < 2 || c[0].Args[len(c[0].Args)-2] != "--" {
		t.Fatalf("argv %+v lacks the -- before the module", c)
	}
}

// M1, held: an EMPTY GONOSUMDB/GOPRIVATE is pinned to a value matching no
// module, never exported empty (#522) and never left to GOROOT/go.env.
func TestReview204EmptySkipVariablesArePinnedToNoMatch(t *testing.T) {
	cfg := config{sumdb: "sum.golang.org", pinned: "GONOSUMDB=\x00GOPRIVATE=\x00GOSUMDB=sum.golang.org\x00GOVCS="}
	got := map[string]string{}
	for _, kv := range pinnedEnv(cfg, "") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			got[k] = v
		}
		if strings.HasSuffix(kv, "=") && (strings.HasPrefix(kv, "GONOSUMDB=") || strings.HasPrefix(kv, "GOPRIVATE=") || strings.HasPrefix(kv, "GOVCS=")) {
			t.Errorf("empty pin exported: %q", kv)
		}
	}
	if got["GONOSUMDB"] != noMatch || got["GOPRIVATE"] != noMatch {
		t.Fatalf("GONOSUMDB=%q GOPRIVATE=%q, want %q", got["GONOSUMDB"], got["GOPRIVATE"], noMatch)
	}
}

// M1, checked after the call: an answer "verified" is not trusted when the
// environment moved while go ran.
func TestReview204VerifiedIsNotTrustedWhenTheEnvironmentMovedDuringTheCall(t *testing.T) {
	rig(t, cfgOK(), verifiedOut(mod+"@v1.0.0"))
	n := 0
	goEnv = func() (config, error) {
		n++
		c := cfgOK()
		if n >= 3 { // snapshot, drift before the call, then the read AFTER it
			c.nosumdb = "example.com"
		}
		return c, nil
	}
	code, out, msg := drive(mod + "@v1.0.0")
	if code == int(StatusVerified) || strings.Contains(out, "verified after") {
		t.Fatalf("verified although the environment moved during the call: code %d out %q msg %q", code, out, msg)
	}
}

func TestReview204PreflightNamesTheDatabase(t *testing.T) {
	mods := []module.Version{{Path: "github.com/o/r", Version: "v1.0.0"}}
	for _, c := range []struct {
		cfg  config
		want Status
		in   string
	}{
		{config{sumdb: "sum.golang.org"}, StatusVerified, ""},
		{config{sumdb: publicKey}, StatusVerified, ""},
		{config{sumdb: "sum.golang.org+033de0ae+Ac4zctda0e5eza"}, StatusNotPublic, "another database (sum.golang.org)"},
		{config{sumdb: "off"}, StatusNotPublic, "GOSUMDB=off"},
		{config{sumdb: ""}, StatusNotPublic, "GOSUMDB"},
		{config{sumdb: "sum.golang.org", nosumdb: "github.com/o"}, StatusNotPublic, "GONOSUMDB"},
		{config{sumdb: "other.example+abc https://x.example"}, StatusNotPublic, "another database (other.example)"},
	} {
		rig(t, c.cfg)
		r := Preflight(rigCtx, mods)
		if r.Status != c.want || !strings.Contains(r.Message, c.in) {
			t.Errorf("%+v: %s %q, want %s containing %q", c.cfg, r.Status, r.Message, c.want, c.in)
		}
	}
}
