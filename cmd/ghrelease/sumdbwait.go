package main

// The wait for the checksum database (go-fleettools/fleettools#515).
//
// A tag is published the moment it is pushed, but sum.golang.org learns of it
// only when somebody asks (the first `go` command to download it), and until
// then every consumer's `go get` of the fresh tag fails with a 404 from the
// database. So after the release exists, ghrelease asks as a consumer would, with
// the real go command, through package sumdb, and says plainly when it could not
// confirm the answer. Its exit statuses are its own:
//
//	0  verified, or --no-sumdb <reason> (stamped)
//	6  released, NOT verified on sumdb (still absent at the deadline, or
//	   unread: network error, 5xx, an environment that changed; or an INHERITED
//	   opt-out, GOSUMDB=off / GOPRIVATE / another database, stamped in the notes)
//	7  the database and the proxy DISAGREE (a checksum mismatch)

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-gitsafe/gitsafe/relver"
	"github.com/go-gitsafe/gitsafe/sumdb"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const (
	// defaultWaitSumdb: the lag has been seen at minutes; the bound is generous
	// and the flag raises or lowers it.
	defaultWaitSumdb = 45 * time.Minute

	// exitSumdbUnverified: released, but the checksum database was not seen to
	// know the tag (absent at the deadline, or unread). Never a pass.
	exitSumdbUnverified = 6
	// exitSumdbMismatch: the checksum database and the proxy disagree.
	exitSumdbMismatch = 7
)

// waitSumdb is the seam the tests replace; the default is the real wait, which
// runs the go command.
var waitSumdb = func(ctx context.Context, mods []module.Version, o sumdb.Options) sumdb.Result {
	return sumdb.Wait(ctx, mods, o)
}

// modulePath is the module path a tag of repo names: github.com/<repo>, then
// the tag's directory for a nested module, then /vN for a major version of 2 or
// more (unless the directory already ends in it). It is DERIVED, not read from a
// go.mod: a module whose go.mod declares another path (a vanity import path) is
// not found by it, and the wait then reports the database's own answer for the
// derived path rather than guessing.
func modulePath(repo, tag string) (path, version string, err error) {
	dir, ver, ok := relver.SplitTag(tag)
	if !ok || !semver.IsValid(ver) {
		return "", "", fmt.Errorf("%q is not a version tag", tag)
	}
	path = "github.com/" + repo
	if dir != "" {
		path += "/" + dir
	}
	if major := semver.Major(ver); major != "v0" && major != "v1" && !strings.HasSuffix(path, "/"+major) {
		path += "/" + major
	}
	return path, ver, nil
}

// preflightSumdb is the seam for the environment check made BEFORE anything is
// merged or tagged; the default asks the real go command.
var preflightSumdb = func(ctx context.Context, mods []module.Version) sumdb.Result {
	return sumdb.Preflight(ctx, mods)
}

// inheritedOptOut says why the environment of this shell makes a wait on the
// public checksum database meaningless (GOSUMDB=off, a GOPRIVATE/GONOSUMDB match,
// another database than sum.golang.org), or "". It is an opt-out nobody typed:
// the caller stamps it in the release notes and does not exit 0 as verified.
func inheritedOptOut(repo, tag string) string {
	path, ver, err := modulePath(repo, tag)
	if err != nil {
		return "" // sumdbWait says it after the release
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if r := preflightSumdb(ctx, []module.Version{{Path: path, Version: ver}}); r.Status == sumdb.StatusNotPublic {
		return r.Message
	}
	return ""
}

// sumdbWait waits for the checksum database to know repo's tag and returns
// ghrelease's exit status. stdout carries the progress, stderr the verdicts.
func sumdbWait(repo, tag string, limit time.Duration, stdout, stderr io.Writer) int {
	path, ver, err := modulePath(repo, tag)
	if err != nil {
		fmt.Fprintf(stderr, "ghrelease: released, NOT verified on sumdb: %v\n", err)
		return exitSumdbUnverified
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(stdout, "waiting up to %s for the checksum database to know %s@%s (--wait-sumdb)\n", limit, path, ver)
	r := waitSumdb(ctx, []module.Version{{Path: path, Version: ver}}, sumdb.Options{Deadline: limit, Out: stdout})
	switch r.Status {
	case sumdb.StatusVerified:
		fmt.Fprintf(stdout, "%s@%s is verified on the checksum database\n", path, ver)
		return 0
	case sumdb.StatusNotPublic:
		// Not reached from execute (inheritedOptOut answers first), but never a pass.
		fmt.Fprintf(stderr, "ghrelease: released, NOT verified on sumdb (%s@%s is not in the public checksum database): %s\n", path, ver, r.Message)
		return exitSumdbUnverified
	case sumdb.StatusMismatch:
		fmt.Fprintf(stderr, "ghrelease: released, but the checksum database and the proxy DISAGREE about %s@%s: %s\n", path, ver, r.Message)
		return exitSumdbMismatch
	}
	fmt.Fprintf(stderr, "ghrelease: released, NOT yet verified on sumdb (%s): %s\n", r.Status, r.Message)
	fmt.Fprintf(stderr, "ghrelease: the tag and the release stand; a consumer's go get may fail with a 404 until the database knows %s@%s\n", path, ver)
	return exitSumdbUnverified
}
