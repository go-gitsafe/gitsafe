package sumdb

import (
	"crypto/rand"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb"
	"golang.org/x/mod/sumdb/note"
)

// A GOSUMDB naming the public database with another key or URL is not the
// public database (fake go).
func TestKeyedPublicNameFake(t *testing.T) {
	rig(t, config{sumdb: "sum.golang.org+abc+def https://x.example"}, verifiedOut(mod+"@v1.0.0"))
	r := Wait(rigCtx, []module.Version{{Path: mod, Version: "v1.0.0"}}, Options{})
	if r.Status != StatusNotPublic {
		t.Errorf("Wait: status %s msg %q", r.Status, r.Message)
	}
	if p := Preflight(rigCtx, []module.Version{{Path: mod, Version: "v1.0.0"}}); p.Status != StatusNotPublic {
		t.Errorf("Preflight: status %s msg %q", p.Status, p.Message)
	}
}

// Exactly the default (bare name, or go's own key with no URL) is public;
// anything after it, or any other key, is not.
func TestPublicGOSUMDBExactForms(t *testing.T) {
	for _, c := range []struct {
		sumdb string
		pub   bool
	}{
		{"sum.golang.org", true},
		{"  sum.golang.org  ", true},
		{publicKey, true},
		{"sum.golang.org https://x.example", false},
		{publicKey + " https://x.example", false},
		{"sum.golang.org+033de0ae+Ac4zctda0e5eza+HJyk9SxEdh+s3Ux18htTTAD8OuAn9", false},
		{"sum.golang.org+abc+def", false},
		{"sum.golang.org+abc+def https://x.example", false},
		{"other.example", false},
	} {
		rig(t, config{sumdb: c.sumdb})
		p := Preflight(rigCtx, []module.Version{{Path: mod, Version: "v1.0.0"}})
		if c.pub != (p.Status == StatusVerified) {
			t.Errorf("GOSUMDB %q: status %s msg %q, want public=%v", c.sumdb, p.Status, p.Message, c.pub)
		}
		if !c.pub && p.Status != StatusNotPublic {
			t.Errorf("GOSUMDB %q: status %s, want not public", c.sumdb, p.Status)
		}
	}
}

// The Server option replaces GOSUMDB for the go calls, so the user's own
// GOSUMDB value is not what the verdict is about.
func TestServerOptionOverridesAKeyedGOSUMDB(t *testing.T) {
	rig(t, config{sumdb: "sum.golang.org+abc+def https://x.example"}, verifiedOut(mod+"@v1.0.0"))
	r := Wait(rigCtx, []module.Version{{Path: mod, Version: "v1.0.0"}}, Options{Server: "https://sumdb.example"})
	if r.Status == StatusNotPublic {
		t.Errorf("a Server override was refused as not public: %q", r.Message)
	}
}

// Real go: a database signed by a key generated here, named sum.golang.org,
// vouches for a module the public database never saw.
func TestKeyedPublicNameRealGo(t *testing.T) {
	m := newRealModule(t)
	skey, vkey, err := note.GenerateKey(rand.Reader, PublicDatabase)
	if err != nil {
		t.Fatal(err)
	}
	h := sumdb.NewServer(sumdb.NewTestServer(skey, func(path, vers string) ([]byte, error) {
		if path != realPath || vers != realVer {
			return nil, os.ErrNotExist
		}
		return m.gosum, nil
	}))
	dbSrv := httptest.NewServer(h)
	defer dbSrv.Close()
	px := m.proxy(t, 0, "", nil)
	realGo(t, vkey+" "+dbSrv.URL, px.URL)
	publicGOSUMDB = []string{PublicDatabase, publicKey} // production value, not the test stand-in
	code, out, errs := drive(realPath + "@" + realVer)
	if code == 0 {
		t.Errorf("exit 0 against a private database carrying the public name: out %q err %q", out, errs)
	}
	if strings.Contains(out, "verified after") {
		t.Errorf("verified line printed: %q", out)
	}
}
