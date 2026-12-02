// Package sumdb waits until the Go checksum database (sum.golang.org, or
// whatever GOSUMDB names) knows each module@version it is given, and reports
// VERIFIED only then. It is the one implementation behind ghrelease's
// post-tag wait (go-fleettools/fleettools#515); fleettools' sumwait ported
// from it.
//
// References opened for this port: https://go.dev/ref/mod#checksum-database
// (the database is read at $base/lookup/$module@$version, module and version
// case-encoded) and https://go.dev/ref/mod#environment-variables (GONOSUMDB is a
// list of path.Match globs of module-path prefixes for which go does not verify
// against the database, and defaults to GOPRIVATE). GONOSUMCHECK is not in that
// reference and is pinned here only because the go command is the oracle.
//
// ⛔ WHY THIS EXISTS. Right after a module is tagged, `go install mod/cmd/x@vN`
// fails with "verifying module: reading https://sum.golang.org/lookup/mod@vN:
// 404 Not Found" for about thirty minutes (seen 2026-11-29 20:57 and 21:20 for
// github.com/go-slides/slides@v0.31.0, tagged 20:50). The sumdb must never be
// bypassed (GONOSUMDB, GOFLAGS=-insecure), and a shell loop is refused by
// guard-bash, so the fleet needed a program that waits.
//
// ⛔ THE go COMMAND IS THE ORACLE, NOT A RE-IMPLEMENTATION OF IT. Two rounds
// re-implemented GOPROXY/GOSUMDB resolution here and both diverged from cmd/go
// (an http:// entry skipped, a "|" list that go fails but sumwait answered, a
// redirect to http followed...). Each round now runs the real toolchain, with
// the user's environment, on a throwaway module:
//
//	go mod download -json <path>@<version>
//
// Why that call answers what `go get`/`go install` answer (Go 1.27.4 source):
//   - modfetch/fetch.go:480 hashZip and :856 checkGoMod call checkModSum for
//     the zip and for the go.mod; checkModSum (:863-894) returns early ONLY when
//     go.sum already lists the pair (:876, :884), else calls useSumDB then
//     checkSumDB (:958) -> lookupSumDB (sumdb.go:70) -> db.Lookup, which dials
//     the database through dbDial/initBase (sumdb.go:88, :176: GOSUMDB, the
//     /sumdb/<name>/supported probe, TryProxies with proxy.go:138 semantics,
//     web.DefaultSecurity redirects and http rules, GOPROXY bare hosts...).
//   - So the two shortcuts are closed: the throwaway module has no go.sum (it
//     is removed before every call), and every call has a FRESH GOMODCACHE, so
//     neither a cached zip nor a cached sumdb lookup (dbClient.ReadCache,
//     sumdb.go:288, reads GOMODCACHE/cache/download/sumdb) can answer for it.
//   - The module's JSON carries Sum and GoModSum only once both were hashed AND
//     checked, with no Error: that is the verdict VERIFIED.
//
// ⛔ THE USER'S TOOLCHAIN, RESOLVED ONCE. Every round runs with GOTOOLCHAIN=local
// (a switch would download a toolchain per round), so a `go` on PATH older than
// the module's `go` line answers "requires go >= X" forever. The user's
// effective toolchain is therefore resolved ONCE with `go env GOROOT` (run with
// the user's environment, so GOTOOLCHAIN switching applies) and every round
// runs <GOROOT>/bin/go. "requires go >=" is permanent (exit 2), never retried.
//
// ⛔ A CHECKSUM MISMATCH ("SECURITY ERROR") IS A VERDICT: exit 3 at once, never
// retried. GOFLAGS is split as cmd/go splits it (quoted.go), so a quoted
// -modfile/-insecure is refused too. On SIGINT/SIGTERM the go call's process
// group is killed and reaped before the run directory is removed (exit 130).
//
// ⛔ THREE ANSWERS, NEVER TWO. VERIFIED (exit 0 and no Error) ; ABSENT (the
// checksum database or the proxy answered 404/410 for THAT module@version:
// go's message names the module and the status) ; anything else is UNREAD,
// with go's message quoted (bounded and sanitised). An unread answer is not an
// absence, so a run whose last answer for a module was unread exits 2, never 1.
// Classification reads go's own message (the JSON Error field is a string, and
// go prints no status code), so it accepts only the shapes cmd/go emits for a
// 404/410 about THIS module@version; a message it does not recognise is unread.
//
// ⛔ THE LOOP IS BOUNDED BY A COUNT AND A DEADLINE, BOTH COMPUTED BEFORE THE
// FIRST ROUND (#327): what the database answers is not a bound this command
// controls. The run ends by --deadline + killMargin + waitDelay at the latest:
// every go call runs under one context that kills its process group.
package sumdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const (
	minInterval = 15 * time.Second
	maxTimeout  = 24 * time.Hour
	maxBackoff  = 10 * time.Minute
	excerptLen  = 200
	finalMargin = 5 * time.Second
	// waitDelay bounds how long a killed go call's pipes are waited for.
	waitDelay = 2 * time.Second
	maxOutput = 256 << 10
)

// publicKey is the verifier key cmd/go ships for the public database
// (cmd/go/internal/modfetch/key.go:8, Go 1.27.4).
const publicKey = "sum.golang.org+033de0ae+Ac4zctda0e5eza+HJyk9SxEdh+s3Ux18htTTAD8OuAn8"

// publicGOSUMDB lists the whole GOSUMDB values (fields joined by one space)
// that mean the public database: the bare default and go's own key, with no
// URL. A variable only so the hermetic real-go tests can stand a signed test
// database (key and URL) in for it.
var publicGOSUMDB = []string{PublicDatabase, publicKey}

// The seams, replaced by tests and by nothing in main.
var (
	now      = time.Now
	sleep    = time.Sleep
	goEnv    = readGoEnv
	goCmd    = "go"
	cacheDir = os.UserCacheDir
	// goTimeout bounds ONE go call (a download included).
	goTimeout = 2 * time.Minute
	// goEnvTimeout bounds ONE `go env` (the snapshot and every re-read).
	goEnvTimeout = 30 * time.Second
	// killMargin is how far past --deadline a go call started in the last round
	// may run before its process group is killed: a slow 404 (the database
	// fetching from the origin) must not be cut at the deadline and turned into
	// UNREAD. The whole run therefore ends by --deadline + killMargin + waitDelay.
	killMargin = 10 * time.Second
	// jitter lengthens a delay by up to a quarter, so that agents started
	// together do not hit the shared database in step. It never shortens it:
	// the round count is bounded by deadline/interval.
	jitter = func(d time.Duration) time.Duration { return d + rand.N(d/4+1) }
)

// backoff is the delay after round n (1-based): interval doubled each round,
// capped at maxBackoff (but never under the interval), then jittered.
func backoff(interval time.Duration, n int) time.Duration {
	d := interval
	for i := 1; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	if d > maxBackoff {
		d = max(maxBackoff, interval)
	}
	return jitter(d)
}

// excerpt is a bounded, printable-ASCII, single-line view of a message.
func excerpt(b []byte) string {
	if len(b) > excerptLen {
		b = b[:excerptLen]
	}
	out := make([]byte, 0, len(b))
	for _, c := range b {
		switch {
		case c >= 0x20 && c < 0x7f:
			out = append(out, c)
		case c == '\n' || c == '\t' || c == '\r':
			out = append(out, ' ')
		default:
			out = append(out, '?')
		}
	}
	return strings.TrimSpace(string(out))
}

// Status is the overall verdict of a Wait. The numbers are the exit statuses
// sumwait has always used, so a caller can pass them on.
type Status int

const (
	// StatusVerified: every module is verified against the database.
	StatusVerified Status = 0
	// StatusAbsent: the deadline passed with some module still absent (404/410).
	StatusAbsent Status = 1
	// StatusUnread: a usage error, a refusal, or a module whose LAST answer was
	// unread (network error, 5xx, a message not recognised). Unread is not absent
	// and is never a pass.
	StatusUnread Status = 2
	// StatusMismatch: the database and the download disagree (SECURITY ERROR).
	StatusMismatch Status = 3
	// StatusNotPublic: the go command will not consult a checksum database for
	// the module (GOPRIVATE/GONOSUMDB match, or GOSUMDB=off), so there is nothing
	// to wait for. It is said, never waited on, and it is not a verification.
	StatusNotPublic Status = 4
)

func (s Status) String() string {
	switch s {
	case StatusVerified:
		return "verified"
	case StatusAbsent:
		return "absent"
	case StatusUnread:
		return "unread"
	case StatusMismatch:
		return "mismatch"
	case StatusNotPublic:
		return "not public"
	}
	return fmt.Sprintf("status %d", int(s))
}

// Options bounds one Wait.
type Options struct {
	// Deadline (default 90m, at most 24h): no new round starts after it, and a go
	// call still running is killed with its process group at the deadline plus a
	// 10s margin.
	Deadline time.Duration
	// Interval (default 1m, at least 15s) is the first delay between rounds; it
	// doubles each round up to 10m, plus up to a quarter of jitter.
	Interval time.Duration
	// Server, when set, is an https base that replaces the proxy for the sumdb:
	// GOSUMDB becomes "sum.golang.org <Server>" for the go calls.
	Server string
	// Out receives one progress line per module and the final lines; nil is
	// io.Discard.
	Out io.Writer
}

// Result is what a Wait found.
type Result struct {
	Status Status
	// Message explains any status other than StatusVerified, in one or more
	// lines, ready to print.
	Message string
}

// Wait blocks until the go command can verify every module against the
// checksum database, the deadline passes, or ctx ends (a cancelled ctx kills
// the go call in flight, removes the run directory and answers StatusUnread).
func Wait(ctx context.Context, mods []module.Version, o Options) Result {
	if o.Deadline == 0 {
		o.Deadline = 90 * time.Minute
	}
	if o.Interval == 0 {
		o.Interval = time.Minute
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Deadline <= 0 || o.Deadline > maxTimeout {
		return unreadf("deadline %s must be in (0, %s]", o.Deadline, maxTimeout)
	}
	if o.Server != "" {
		if u, err := url.Parse(o.Server); err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(o.Server, " \t\r\n") {
			return unreadf("server %q must be an https URL with a host", o.Server)
		}
	}
	if o.Interval < minInterval {
		return unreadf("interval %s is under the %s floor: the database is shared", o.Interval, minInterval)
	}
	if len(mods) == 0 {
		return unreadf("name at least one module@version: a wait is a condition")
	}
	// The package is exported: a Path such as "-modfile=x" must never reach go's
	// argv as a flag, whoever built the list.
	for _, m := range mods {
		if _, err := parseArg(m.Path + "@" + m.Version); err != nil || strings.HasPrefix(m.Path, "-") || m.Path == mainModule || strings.HasPrefix(m.Path, mainModule+"/") {
			return unreadf("module %s@%s refused: not a canonical module@version", m.Path, m.Version)
		}
	}
	return wait(ctx, o.Out, mods, o.Deadline, o.Interval, o.Server)
}

// MaxDeadline is the longest Options.Deadline Wait accepts, for a caller that
// wants to refuse a longer one before it does anything irreversible.
const MaxDeadline = maxTimeout

// PublicDatabase is the name of the database a "verified" answer is about when
// the environment does not say otherwise.
const PublicDatabase = "sum.golang.org"

// Preflight asks what Wait would refuse, without waiting: StatusNotPublic with
// the reason (GOSUMDB=off or empty, a GOPRIVATE/GONOSUMDB match, or a GOSUMDB
// that names a database other than sum.golang.org, so that a verdict about it
// would not be one about the public database), StatusUnread when the
// environment cannot be read or is unfit, StatusVerified when nothing stands in
// the way. A caller that stamps the outcome can do so before it publishes.
func Preflight(_ context.Context, mods []module.Version) Result {
	cfg, err := goEnv()
	if err != nil {
		return unreadf("cannot read the go environment: %v", err)
	}
	if why, st := refusal(cfg, mods); why != "" {
		return Result{Status: st, Message: why}
	}
	return Result{Status: StatusVerified}
}

func unreadf(format string, a ...any) Result {
	return Result{Status: StatusUnread, Message: fmt.Sprintf(format, a...)}
}

// ParseModule reads module@version, splitting at the LAST '@' and validating
// the pair with module.Check, which also refuses "latest" and non-canonical
// versions.
func ParseModule(a string) (module.Version, error) { return parseArg(a) }

// parseArg splits module@version at the LAST '@' and validates the pair with
// module.Check, which also refuses "latest" and non-canonical versions.
func parseArg(a string) (module.Version, error) {
	// Without an '@' the whole argument is the path and the version is empty,
	// so the one guard below needs no index arithmetic.
	path, ver := a, ""
	if i := strings.LastIndex(a, "@"); i >= 0 {
		path, ver = a[:i], a[i+1:]
	}
	if path == "" || ver == "" {
		return module.Version{}, fmt.Errorf("%q is not module@version", a)
	}
	m := module.Version{Path: path, Version: ver}
	if err := module.Check(m.Path, m.Version); err != nil {
		return module.Version{}, fmt.Errorf("%q: %v", a, err)
	}
	// The go command only ever looks up a canonical version, "v1" never.
	if v := strings.TrimSuffix(m.Version, "+incompatible"); semver.Canonical(v) != v {
		return module.Version{}, fmt.Errorf("%q: version %q is not canonical", a, m.Version)
	}
	return m, nil
}

// config is what `go env` (and the environment) says about the checks that
// would make a wait meaningless. It is read only to REFUSE; the go calls
// interpret the same variables themselves.
type config struct {
	sumdb, nosumdb, flags string
	// goroot is the GOROOT of the toolchain the USER's environment selects
	// (GOTOOLCHAIN switching applied by `go env`); "" means run goCmd as is.
	goroot string
	// pinned is the snapshot of every module-related variable (pinnedVars) as
	// NUL-joined KEY=VALUE entries, so config stays comparable. Every round
	// runs with GOENV=off and exactly these values: a `go env -w` by another
	// session between rounds cannot change what a later round does.
	pinned string
	// server is set by wait when Options.Server replaces GOSUMDB for the go calls
	// (the pin then names the public database by construction).
	server bool
}

// pinnedVars are the variables that touch module fetching or verification and
// that cmd/go reads from the GOENV file as well as the environment
// (cmd/go/internal/cfg/cfg.go: Getenv/EnvOrAndChanged). GOFLAGS, GOWORK,
// GOTOOLCHAIN and GOMODCACHE are set by the runner itself.
var pinnedVars = []string{
	"GOSUMDB", "GONOSUMDB", "GONOSUMCHECK", "GOPRIVATE", "GONOPROXY", "GOPROXY",
	"GOINSECURE", "GOVCS", "GOAUTH", "GOPATH",
}

func readGoEnv() (config, error) {
	// `go env` goes through toolchain selection, so GOROOT is the root of the
	// toolchain a plain `go install` would run (GOTOOLCHAIN=go1.27.4+auto
	// included), resolved once for the whole run.
	args := append([]string{"env", "-json", "GOFLAGS", "GOROOT"}, pinnedVars...)
	// Bounded like every other go call: a GOTOOLCHAIN switch downloading a
	// toolchain, or a stuck filesystem, must not outlive the run's hard end.
	ctx, cancel := context.WithTimeout(context.Background(), goEnvTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, goCmd, args...)
	out, errb := &capped{max: maxOutput}, &capped{max: maxOutput}
	c.Stdout, c.Stderr = out, errb
	c.WaitDelay = waitDelay
	ownProcessGroup(c)
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return config{}, fmt.Errorf("go env: cut after %s: %v", goEnvTimeout, err)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return config{}, fmt.Errorf("go env: %v: %s", err, excerpt(errb.buf.Bytes()))
		}
		return config{}, fmt.Errorf("go env: %v", err)
	}
	return parseGoEnv(out.buf.Bytes())
}

// parseGoEnv reads the JSON `go env -json` prints.
func parseGoEnv(out []byte) (config, error) {
	var m map[string]string
	if err := json.Unmarshal(out, &m); err != nil {
		return config{}, fmt.Errorf("go env: %v", err)
	}
	c := config{sumdb: m["GOSUMDB"], nosumdb: m["GONOSUMDB"], flags: m["GOFLAGS"], goroot: m["GOROOT"]}
	if c.goroot == "" {
		// One source of truth: the toolchain is whatever `go env GOROOT` says
		// under the user's environment, never a guess from the process's.
		return config{}, errors.New("go env printed no GOROOT")
	}
	pins := make([]string, len(pinnedVars))
	for i, k := range pinnedVars {
		pins[i] = k + "=" + m[k]
	}
	c.pinned = strings.Join(pins, "\x00")
	// cmd/go: GONOSUMDB defaults to GOPRIVATE; both are checked here, which is
	// the safe side (a refusal, never a wrong pass).
	if p := m["GOPRIVATE"]; p != "" && p != c.nosumdb {
		if c.nosumdb != "" {
			c.nosumdb += ","
		}
		c.nosumdb += p
	}
	return c, nil
}

const safeGoFlagsText = "-mod=mod|readonly|vendor, -modcacherw, -v, -x"

// safeGoFlag reports whether a GOFLAGS word cannot change which .sum go reads
// nor switch the checksum database off. Both the -flag and --flag spellings
// are go's (flag package).
func safeGoFlag(f string) bool {
	if r, ok := strings.CutPrefix(f, "--"); ok {
		f = r
	} else if r, ok := strings.CutPrefix(f, "-"); ok {
		f = r
	} else {
		return false
	}
	switch f {
	case "mod=mod", "mod=readonly", "mod=vendor", "modcacherw", "v", "x":
		return true
	}
	return false
}

// refusal says why there is nothing to wait for, or "".
func refusal(cfg config, mods []module.Version) (string, Status) {
	if f := strings.Fields(cfg.sumdb); len(f) == 0 {
		return "GOSUMDB is empty: there is no checksum database to wait for", StatusNotPublic
	} else if f[0] == "off" {
		return "GOSUMDB=off: there is no checksum database to wait for", StatusNotPublic
	}
	// GOFLAGS is split as cmd/go splits it (quoted.Split): a word go reads as
	// -modfile=x must not pass here as `"-modfile=x"`. What go cannot parse, go
	// would not run either, and its words cannot be vouched for.
	words, err := splitQuoted(cfg.flags)
	if err != nil {
		return "GOFLAGS cannot be parsed (" + err.Error() + "): the flags go would apply are unknown", StatusUnread
	}
	// An ALLOW-list: a flag that moves where go reads its .sum (-modfile,
	// -overlay, whose "go.sum" key resolves against the run directory) or turns
	// the database off (-insecure) would end a check before the database and give
	// a false 0. A deny-list failed twice (-modfile, then -overlay), so every word
	// not known to leave the check alone is refused, by name.
	for _, f := range words {
		if !safeGoFlag(f) {
			return "GOFLAGS has " + excerpt([]byte(f)) + ", which is not known to leave the checksum check alone (allowed: " + safeGoFlagsText + "): go could read another .sum or skip the checksum database", StatusUnread
		}
	}
	// GOINSECURE does not disable checksum validation (cmd/go alldocs.go), so
	// it is not a reason to refuse.
	for _, m := range mods {
		if module.MatchPrefixPatterns(cfg.nosumdb, m.Path) {
			// The message reaches PUBLIC release notes (ghrelease stamps it): the
			// variable NAMES and the one glob that matched, bounded and on one
			// line, never the whole list (other hosts, other organisations).
			return fmt.Sprintf("%s matches GONOSUMDB/GOPRIVATE (glob %q): the go command will not consult the checksum database for it, so there is nothing to wait for", m.Path, matchingGlob(cfg.nosumdb, m.Path)), StatusNotPublic
		}
	}
	// A verdict about another database is not one about the public database.
	// Said here, not only in Preflight: Wait is exported. Only the NAME is
	// published, never the key or the URL that follow it. A GOSUMDB naming the
	// public database with another key or URL is another database too: go trusts
	// what that key signs.
	if !cfg.server && !slices.Contains(publicGOSUMDB, strings.Join(strings.Fields(cfg.sumdb), " ")) {
		name, _, _ := strings.Cut(strings.Fields(cfg.sumdb)[0], "+")
		return fmt.Sprintf("GOSUMDB names another database (%[2]s), key or URL than the default %[1]s: a verdict about it is not one about the public database", PublicDatabase, excerpt([]byte(name))), StatusNotPublic
	}
	return "", StatusVerified
}

// matchingGlob is the first element of a GONOSUMDB-style list that matches
// path, folded by excerpt (bounded, one line, printable ASCII).
func matchingGlob(list, path string) string {
	for _, g := range strings.Split(list, ",") {
		if module.MatchPrefixPatterns(g, path) {
			return excerpt([]byte(g))
		}
	}
	return ""
}

// answer is one reading of the go command about one module.
type answer int

const (
	unread answer = iota
	notYet
	indexed
)

// downloadJSON is the part of `go mod download -json` that sumwait reads.
type downloadJSON struct {
	Path, Version, Error, Sum, GoModSum string
}

// permanent lists go messages about the configuration alone: no later round
// can differ, so the run ends instead of retrying for the whole deadline.
var permanent = []string{
	"invalid proxy URL scheme",
	"GOPROXY list is not the empty string",
	"disabled by GOPROXY=off",
	"invalid GOSUMDB",
	"missing GOSUMDB",
	"checksum database disabled by GOSUMDB=off",
	// A module whose go line is above the user's toolchain (GOTOOLCHAIN=local
	// is forced for the calls): no later round can differ.
	"requires go >=",
	// GOFLAGS go cannot parse (refusal checks the same words first).
	"parsing $GOFLAGS",
}

// securityMarker is what cmd/go prints when the checksum database and the
// download disagree: not a wait, a verdict.
const securityMarker = "SECURITY ERROR"

// statusMismatch is the exit status of a checksum mismatch, apart from 2 (could
// not look) and 1 (not yet): the module is NOT what the database recorded.
const statusMismatch = 3

// classify reads one go call. fatal is a message that no retry can change.
func classify(m module.Version, stdout, stderr []byte, runErr error) (ans answer, detail, fatal string) {
	if errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, fs.ErrNotExist) {
		return unread, runErr.Error(), runErr.Error()
	}
	var j downloadJSON
	if err := json.NewDecoder(bytes.NewReader(stdout)).Decode(&j); err != nil {
		d := "go printed no result"
		if runErr != nil {
			d += " (" + runErr.Error() + ")"
		}
		if s := excerpt(stderr); s != "" {
			d += ": " + s
		}
		return unread, d, ""
	}
	if j.Path != m.Path || j.Version != m.Version {
		return unread, fmt.Sprintf("go answered for %s@%s, not for this module", j.Path, j.Version), ""
	}
	if j.Error == "" {
		if runErr == nil && j.Sum != "" && j.GoModSum != "" {
			return indexed, "", ""
		}
		return unread, "go reported neither an error nor the module's checksums", ""
	}
	// Only go's own words decide: whatever follows "server response:" is the
	// body of an HTTP error, written by a proxy or an origin, and could spell
	// any marker (web.HTTPError.Error, cmd/go/internal/web/http.go).
	own, _, _ := strings.Cut(j.Error, "server response:")
	if strings.Contains(own, securityMarker) {
		msg := excerpt([]byte(j.Error))
		return unread, msg, securityMarker + ": the checksum database and the download disagree: " + msg
	}
	for _, p := range permanent {
		if strings.Contains(own, p) {
			return unread, excerpt([]byte(j.Error)), excerpt([]byte(j.Error))
		}
	}
	if isAbsent(m, j.Error) {
		return notYet, excerpt([]byte(j.Error)), ""
	}
	return unread, excerpt([]byte(j.Error)), ""
}

// isAbsent reports whether go's message is a 404 or 410 about THIS module,
// in one of the shapes cmd/go emits (module.VersionError prefixes the message
// with "<path>@<version>: "):
//
//	<m>: verifying module|go.mod: reading <db>/lookup/<esc path>@<esc ver>: 404 Not Found
//	<m>: reading <proxy>/<esc path>/@v/<esc ver>.<ext>: 404 Not Found | 410 Gone
//	<m>: invalid version: unknown revision <ver>
//
// (web.HTTPError.Error, modfetch/fetch.go:978 and :968, modfetch/proxy.go).
func isAbsent(m module.Version, msg string) bool {
	first, _, _ := strings.Cut(msg, "\n")
	rest, ok := strings.CutPrefix(first, m.Path+"@"+m.Version+": ")
	if !ok {
		return false
	}
	// parseArg accepted the pair, so it escapes (FuzzParseArg holds that); a
	// pair that did not would give "" and match no url.
	ep, _ := module.EscapePath(m.Path)
	ev, _ := module.EscapeVersion(m.Version)
	// The go.mod check nests the module's own error: "verifying go.mod:
	// <m>/go.mod: reading ..." (fetch.go:853, observed with go 1.27.4).
	for _, noun := range []string{
		"verifying module: reading ",
		"verifying go.mod: reading ",
		"verifying go.mod: " + m.Path + "@" + m.Version + "/go.mod: reading ",
	} {
		if r, ok := strings.CutPrefix(rest, noun); ok {
			return notFoundRead(r, "/lookup/"+ep+"@"+ev)
		}
	}
	if r, ok := strings.CutPrefix(rest, "reading "); ok {
		return notFoundRead(r, "/"+ep+"/@v/"+ev+".")
	}
	return rest == "invalid version: unknown revision "+m.Version
}

// notFoundRead checks "<url>: 404 Not Found" (or 410 Gone) whose url holds needle.
func notFoundRead(r, needle string) bool {
	for _, st := range []string{": 404 Not Found", ": 410 Gone"} {
		if u, ok := strings.CutSuffix(r, st); ok {
			return strings.Contains(u, needle) && !strings.ContainsAny(u, " \t")
		}
	}
	return false
}

// capped keeps the first max bytes written to it and accepts the rest.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// runner owns the throwaway module and runs the go calls.
type runner struct {
	dir string // holds go.mod; removed at the end of the run
	bin string // the go binary every round runs
	env []string

	mu sync.Mutex // held by a go call for its whole life
}

// staleAfter is how old a run-* directory must be to be a dead run's: a live
// run lasts at most maxTimeout plus its kill margin.
const staleAfter = maxTimeout + time.Hour

// sweepStale removes the run-* directories a killed run left behind.
func sweepStale(base string) {
	ents, _ := os.ReadDir(base) // unreadable: nothing to sweep
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "run-") {
			continue
		}
		if info, err := e.Info(); err == nil && now().Sub(info.ModTime()) > staleAfter {
			os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}

func newRunner(cfg config, server string) (*runner, error) {
	base, err := cacheDir()
	if err != nil {
		return nil, fmt.Errorf("no durable directory for the throwaway module: %v", err)
	}
	base = filepath.Join(base, "sumwait")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	sweepStale(base)
	dir, err := os.MkdirTemp(base, "run-")
	if err != nil {
		return nil, err
	}
	// The user's effective toolchain, resolved once (cfg.goroot), is run with
	// GOTOOLCHAIN=local: a module whose go line is above the PATH go still
	// downloads, as it does for `go install` under GOTOOLCHAIN=...+auto.
	bin := goCmd
	if cfg.goroot != "" {
		bin = filepath.Join(cfg.goroot, "bin", "go")
	}
	return &runner{dir: dir, bin: bin, env: pinnedEnv(cfg, server)}, nil
}

// mainModule is the module path of the scratch go.mod each go call runs in; Wait
// refuses paths at or under it.
const mainModule = "sumwait.invalid"

// noMatch is a GONOSUMDB/GOPRIVATE value that matches no real module path
// (".invalid" is reserved, RFC 2606): it stands in for an EMPTY value, which
// cmd/go would read as unset.
//
// The value holds a ':' on purpose: module.CheckPath refuses it in a path
// element, so no module path (Wait validates them) can have it as a prefix, which
// "sumwait.invalid" (a valid path, the run's own main module) could.
const noMatch = "sumwait:pin"

// pinnedEnv is the environment of every round: the process's, then the
// snapshot read at the start, with GOENV=off so the GOENV file is never read
// again. Later entries win (os/exec keeps the last of a duplicate key).
func pinnedEnv(cfg config, server string) []string {
	env := append(os.Environ(),
		"GOENV=off",         // the snapshot below is the whole configuration
		"GOWORK=off",        // a go.work above would hold go.sum lines
		"GOTOOLCHAIN=local", // already resolved: no second switch per round
		"GOFLAGS="+strings.TrimSpace(cfg.flags+" -modcacherw"), // so the cache can be removed
	)
	// ⛔ NEVER an EMPTY pin (go-fleettools/fleettools#522). cmd/go reads KEY= as
	// UNSET and falls through to GOROOT/go.env, so exporting "GONOSUMDB=" pinned
	// nothing, while looking as if it did: a go.env edited between rounds could
	// switch the database off. The two variables that can switch it off are held
	// instead by a NON-empty value that matches no module (noMatch), which
	// go.env cannot override; the others are detected: every round re-reads the
	// snapshot before AND after the go call (drifted) and stops when it moved
	// (go-gitsafe/gitsafe#204 M1).
	for _, kv := range strings.Split(cfg.pinned, "\x00") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if v == "" && (k == "GONOSUMDB" || k == "GOPRIVATE") {
			v = noMatch
		}
		if v != "" {
			env = append(env, k+"="+v)
		}
	}
	if server != "" {
		env = append(env, "GOSUMDB=sum.golang.org "+server)
	}
	return env
}

func (r *runner) close() { os.RemoveAll(r.dir) }

// check runs one go call for m. ctx bounds it (and kills its process group).
func (r *runner) check(ctx context.Context, m module.Version) (answer, string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		return unread, "interrupted", ""
	}
	// A go.sum that lists the pair would end the check before the database
	// (fetch.go:884), and a cached zip would not be hashed again: neither
	// survives from one call to the next.
	os.Remove(filepath.Join(r.dir, "go.sum"))
	if err := os.WriteFile(filepath.Join(r.dir, "go.mod"), []byte("module "+mainModule+"\n"), 0o600); err != nil {
		return unread, err.Error(), ""
	}
	cache, err := os.MkdirTemp(r.dir, "modcache-")
	if err != nil {
		return unread, err.Error(), ""
	}
	defer os.RemoveAll(cache)
	cctx, cancel := context.WithTimeout(ctx, goTimeout)
	defer cancel()
	c := exec.CommandContext(cctx, r.bin, "mod", "download", "-json", "--", m.Path+"@"+m.Version)
	c.Dir = r.dir
	c.Env = append(append([]string(nil), r.env...), "GOMODCACHE="+cache)
	out, errb := &capped{max: maxOutput}, &capped{max: maxOutput}
	c.Stdout, c.Stderr = out, errb
	c.WaitDelay = waitDelay
	ownProcessGroup(c)
	runErr := c.Run()
	if runErr != nil && cctx.Err() != nil {
		runErr = fmt.Errorf("go call cut after %s: %v", goTimeout, runErr)
		if ctx.Err() != nil {
			runErr = fmt.Errorf("go call killed at the run's hard end: %v", runErr)
		}
	}
	return classify(m, out.buf.Bytes(), errb.buf.Bytes(), runErr)
}

type state struct {
	m      module.Version
	ans    answer
	detail string
	done   time.Duration
}

func wait(parent context.Context, out io.Writer, mods []module.Version, timeout, interval time.Duration, server string) Result {
	cfg, err := goEnv()
	if err != nil {
		return unreadf("cannot read the go environment: %v", err)
	}
	snapshot := cfg
	if server != "" {
		cfg.sumdb, cfg.server = "sum.golang.org "+server, true
	}
	if why, st := refusal(cfg, mods); why != "" {
		return Result{Status: st, Message: why}
	}
	r, err := newRunner(cfg, server)
	if err != nil {
		return unreadf("%v", err)
	}
	defer r.close()
	// The hard end is on the REAL clock: it kills what the seams cannot. The
	// caller's ctx ends it sooner (a signal): the go call's process group is
	// killed and reaped before the run directory is removed.
	ctx, cancel := context.WithTimeout(parent, timeout+killMargin)
	defer cancel()
	begin := now()
	deadline := begin.Add(timeout)
	// Delays are never under the interval, so the rounds that fit the deadline
	// number at most timeout/interval, plus the last one scheduled before it.
	limit := int(timeout/interval) + 2

	st := make([]*state, len(mods))
	for i, m := range mods {
		st[i] = &state{m: m, ans: notYet}
	}
	last := false
	for n := 1; ; n++ {
		pending := 0
		for _, s := range st {
			if s.ans == indexed {
				continue
			}
			if why := drifted(snapshot); why != "" {
				return unreadf("%s@%s: %s: nothing to wait for", s.m.Path, s.m.Version, why)
			}
			var fatal string
			s.ans, s.detail, fatal = r.check(ctx, s.m)
			if parent.Err() != nil {
				return unreadf("interrupted while waiting for %s@%s", s.m.Path, s.m.Version)
			}
			if strings.HasPrefix(fatal, securityMarker) {
				return Result{Status: StatusMismatch, Message: fmt.Sprintf("%s@%s: %s", s.m.Path, s.m.Version, fatal)}
			}
			if fatal != "" {
				return unreadf("%s@%s: %s: nothing to wait for", s.m.Path, s.m.Version, fatal)
			}
			if s.ans == indexed {
				// VERIFIED only if the environment is STILL the one the go call was
				// made under: read again AFTER the call (#204 M1), so a change inside
				// the round cannot turn a skipped database into a pass.
				if why := drifted(snapshot); why != "" {
					return unreadf("%s@%s: %s: not trusting the answer", s.m.Path, s.m.Version, why)
				}
				s.done = now().Sub(begin)
				fmt.Fprintf(out, "sumdb: %s@%s verified after %s\n", s.m.Path, s.m.Version, s.done.Round(time.Second))
				continue
			}
			pending++
		}
		if pending == 0 {
			return Result{Status: StatusVerified}
		}
		delay := backoff(interval, n)
		remaining := deadline.Sub(now())
		if n >= limit || last || remaining <= 2*finalMargin {
			return finish(out, st, now(), now().Sub(begin), n)
		}
		if delay > remaining-finalMargin {
			// One last round shortly before the deadline, then stop.
			delay, last = remaining-finalMargin, true
		}
		woke := make(chan struct{})
		go func() { sleep(delay); close(woke) }()
		select {
		case <-woke:
		case <-parent.Done():
			return unreadf("interrupted while waiting")
		}
	}
}

// drifted says why the go environment is no longer the snapshot the run
// started from, or "": an empty value cannot be pinned (#522), so every round
// checks that the configuration go would read is still the one that was
// refused-or-accepted at the start.
func drifted(snapshot config) string {
	cur, err := goEnv()
	if err != nil {
		return "cannot re-read the go environment: " + excerpt([]byte(err.Error()))
	}
	if cur != snapshot {
		return "the go environment changed between rounds (go env -w, or GOROOT/go.env edited), so its pins can no longer be vouched for"
	}
	return ""
}

func finish(out io.Writer, st []*state, at time.Time, elapsed time.Duration, rounds int) Result {
	var absent, unreadMods []string
	for _, s := range st {
		id := s.m.Path + "@" + s.m.Version
		switch s.ans {
		case notYet:
			absent = append(absent, id)
			fmt.Fprintf(out, "sumdb: %s still absent (not yet verifiable), go said: %q\n", id, s.detail)
		case unread:
			unreadMods = append(unreadMods, id)
			fmt.Fprintf(out, "sumdb: %s UNREAD, last answer: %s\n", id, s.detail)
		}
	}
	sort.Strings(absent)
	fmt.Fprintf(out, "sumdb: TIMEOUT after %s, %d round(s)\n", elapsed.Round(time.Second), rounds)
	if len(unreadMods) > 0 {
		return unreadf("unread is not absent: %s could not be read", strings.Join(unreadMods, ", "))
	}
	fmt.Fprintf(out, "sumdb: blocked until at least %s\n", at.UTC().Format(time.RFC3339))
	return Result{Status: StatusAbsent, Message: fmt.Sprintf("the deadline passed with %s still not verifiable", strings.Join(absent, ", "))}
}
