// Package clonestate judges, from local facts only, whether the clones and
// linked worktrees under a root are current, behind, dirty, orphaned or stale.
//
// It never fetches and never touches the network: how far behind a clone is
// is measured against the remote-tracking ref it already has, as of its last
// fetch (FetchedAt), and an unknown stays unknown (BehindKnown false, verdict
// "unknown") instead of reading as "up to date". The one network-shaped fact,
// "this branch is merged on GitHub", is an optional seam (Merged) the caller
// fills in.
//
// A hostile repository must not run anything on the scanner's behalf: git is
// started with no GIT_* from the environment, GIT_OPTIONAL_LOCKS=0,
// core.fsmonitor=false, core.hooksPath=/dev/null and the attributes read from
// the empty tree (so a "filter" or "diff" driver named by the tree is never
// consulted). Paths are confined to the root after EvalSymlinks; a link that
// leaves it is refused and counted, never followed.
//
// References: git-rev-list(1) (--left-right --count), gitrepository-layout(5)
// (FETCH_HEAD, "commondir", "gitdir" of a linked worktree), git-worktree(1).
package clonestate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gitsafe/gitsafe/credurl"
)

// Verdicts, worst-first is the caller's business.
const (
	Current        = "current"
	Behind         = "behind"
	Dirty          = "dirty"
	OrphanWorktree = "orphan-worktree"
	Stale          = "stale"
	Unknown        = "unknown"
)

// Kinds.
const (
	KindClone    = "clone"
	KindWorktree = "worktree"
)

const (
	emptyTree      = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	maxGitFile     = 4096
	defaultDepth   = 4
	defaultRepos   = 20000
	defaultWorkers = 4
	maxWorkers     = 16
)

// State is what is known about one clone or worktree.
type State struct {
	Path        string // absolute, under the root
	Kind        string // KindClone | KindWorktree
	Branch      string // "" when detached
	Upstream    string // "" when none
	Remote      string // origin URL with credentials removed
	Ahead       int
	Behind      int
	BehindKnown bool
	FetchedAt   time.Time // zero: never fetched, or unknown
	Dirty       int       // tracked files with changes
	Untracked   int
	DirtyKnown  bool
	LastCommit  time.Time // zero: unknown
	Verdict     string
	Why         string
}

// Unread is what the scan could not see, never folded into a verdict.
type Unread struct {
	Escaped        []string // links or git dirs that leave the root (refused)
	TimedOut       []string // repositories past the per-repo timeout
	Failed         []string // "path: reason"
	CredentialURLs []string // repositories whose remote URL carried credentials
	Capped         bool     // MaxRepos reached: the scan is partial
	Scanned        int
	Elapsed        time.Duration
}

// Merged is the optional seam answering "is this branch merged on GitHub".
// repo is "owner/name". A nil Merged means "merge state not measured".
type Merged interface {
	IsMerged(repo, branch string) (bool, error)
}

// Options bounds and configures a scan. The zero value is usable.
type Options struct {
	Concurrency int           // default 4, at most 16
	Timeout     time.Duration // per repository; default 5s
	MaxDepth    int           // directories below root searched for repositories; default 4
	MaxRepos    int           // default 20000
	StaleAfter  time.Duration // no commit for this long and clean: "stale"; default 90 days
	Merged      Merged
	Cache       *Cache
	Git         string           // git binary; default "git"
	Now         func() time.Time // default time.Now
}

func (o Options) norm() Options {
	if o.Concurrency <= 0 {
		o.Concurrency = defaultWorkers
	}
	o.Concurrency = min(o.Concurrency, maxWorkers)
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = defaultDepth
	}
	if o.MaxRepos <= 0 {
		o.MaxRepos = defaultRepos
	}
	if o.StaleAfter <= 0 {
		o.StaleAfter = 90 * 24 * time.Hour
	}
	if o.Git == "" {
		o.Git = "git"
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Scan finds every clone and linked worktree under root (a directory; symlinks
// in it are resolved once, then nothing below it is followed) and judges each.
// The result is sorted by path. An error is returned only when the scan could
// not start (root unreadable, git missing); everything else is in Unread.
func Scan(ctx context.Context, root string, opt Options) ([]State, Unread, error) {
	opt = opt.norm()
	start := opt.Now()
	var un Unread
	if !filepath.IsAbs(root) {
		return nil, un, fmt.Errorf("clonestate: root %q is not absolute", root)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, un, fmt.Errorf("clonestate: root: %w", err)
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return nil, un, fmt.Errorf("clonestate: root %q is not a directory", root)
	}
	if _, err := exec.LookPath(opt.Git); err != nil {
		return nil, un, fmt.Errorf("clonestate: %w", err)
	}

	repos := find(real, opt, &un)

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, opt.Concurrency)
	out := make([]State, 0, len(repos))
	for _, r := range repos {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(r repo) {
			defer wg.Done()
			defer func() { <-sem }()
			st, note := judgeRepo(ctx, real, r, opt)
			mu.Lock()
			defer mu.Unlock()
			out = append(out, st)
			switch note.kind {
			case noteTimeout:
				un.TimedOut = append(un.TimedOut, st.Path)
			case noteEscaped:
				un.Escaped = append(un.Escaped, st.Path)
			case noteCreds:
				un.CredentialURLs = append(un.CredentialURLs, st.Path)
			}
		}(r)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	sort.Strings(un.Escaped)
	sort.Strings(un.TimedOut)
	sort.Strings(un.Failed)
	sort.Strings(un.CredentialURLs)
	un.Scanned = len(out)
	un.Elapsed = opt.Now().Sub(start)
	return out, un, ctx.Err()
}

type repo struct {
	path    string
	gitFile bool // .git is a file: a linked worktree
}

// find walks root without following any symlink. A symlink whose target lies
// outside root is counted in un.Escaped; one inside is skipped (the target is
// found on its own path).
func find(root string, opt Options, un *Unread) []repo {
	var found []repo
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if len(found) >= opt.MaxRepos {
			un.Capped = true
			return
		}
		g := filepath.Join(dir, ".git")
		if fi, err := os.Lstat(g); err == nil {
			switch {
			case fi.Mode()&fs.ModeSymlink != 0:
				un.Escaped = append(un.Escaped, dir)
			case fi.IsDir():
				found = append(found, repo{path: dir})
			case fi.Mode().IsRegular():
				found = append(found, repo{path: dir, gitFile: true})
			}
			return // never descend into a repository
		}
		if depth >= opt.MaxDepth {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			un.Failed = append(un.Failed, dir+": "+err.Error())
			return
		}
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			if e.Type()&fs.ModeSymlink != 0 {
				if t, err := filepath.EvalSymlinks(p); err == nil && !within(root, t) {
					un.Escaped = append(un.Escaped, p)
				}
				continue
			}
			if e.IsDir() {
				walk(p, depth+1)
			}
		}
	}
	walk(root, 0)
	return found
}

// within reports whether p is root or below it (both already resolved).
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

type noteKind int

const (
	noteNone noteKind = iota
	noteTimeout
	noteEscaped
	noteCreds
)

type note struct{ kind noteKind }

// layout is the git directory facts read from files only (no git process), so
// the cache key and the orphan check cost stats, not forks.
type layout struct {
	gitdir    string // this checkout's git dir
	common    string // the shared git dir (FETCH_HEAD, refs live here)
	worktree  bool
	orphan    bool
	orphanWhy string
	escaped   bool
}

func readLayout(root string, r repo) layout {
	if !r.gitFile {
		g := filepath.Join(r.path, ".git")
		return layout{gitdir: g, common: g}
	}
	l := layout{worktree: true}
	b, err := readSmall(filepath.Join(r.path, ".git"))
	if err != nil {
		return layout{worktree: true, orphan: true, orphanWhy: "unreadable .git file"}
	}
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return layout{worktree: true, orphan: true, orphanWhy: "malformed .git file"}
	}
	gd = strings.TrimSpace(gd)
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(r.path, gd)
	}
	real, err := filepath.EvalSymlinks(gd)
	if err != nil {
		return layout{worktree: true, orphan: true, orphanWhy: "its git dir is gone (the main clone was removed or moved)"}
	}
	if !within(root, real) {
		l.escaped = true
		return l
	}
	l.gitdir = real
	l.common = real
	if c, err := readSmall(filepath.Join(real, "commondir")); err == nil {
		cd := strings.TrimSpace(string(c))
		if !filepath.IsAbs(cd) {
			cd = filepath.Join(real, cd)
		}
		rc, err := filepath.EvalSymlinks(cd)
		switch {
		case err != nil:
			l.orphan, l.orphanWhy = true, "the main clone's git dir is gone"
		case !within(root, rc):
			l.escaped = true
		default:
			l.common = rc
		}
	}
	return l
}

func readSmall(p string) ([]byte, error) {
	buf := make([]byte, maxGitFile)
	n := 0
	f, err := os.Open(p)
	if err == nil {
		defer f.Close()
		n, err = f.Read(buf)
	}
	if n == 0 {
		if err == nil {
			err = errors.New("empty file")
		}
		return nil, err
	}
	return buf[:n], nil
}

func mtime(p string) int64 {
	if fi, err := os.Stat(p); err == nil {
		return fi.ModTime().UnixNano()
	}
	return 0
}

func (l layout) key() string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", mtime(filepath.Join(l.gitdir, "HEAD")),
		mtime(filepath.Join(l.gitdir, "index")), mtime(filepath.Join(l.gitdir, "logs", "HEAD")),
		mtime(filepath.Join(l.common, "FETCH_HEAD")), mtime(filepath.Join(l.common, "packed-refs")))
}

// judgeRepo reads one repository. It never returns a verdict it did not measure.
func judgeRepo(ctx context.Context, root string, r repo, opt Options) (State, note) {
	st := State{Path: r.path, Kind: KindClone}
	if r.gitFile {
		st.Kind = KindWorktree
	}
	l := readLayout(root, r)
	switch {
	case l.escaped:
		st.Verdict, st.Why = Unknown, "its git directory leaves the scanned root (refused)"
		return st, note{noteEscaped}
	case l.orphan:
		st.Verdict, st.Why = OrphanWorktree, l.orphanWhy
		return st, note{}
	}
	key := l.key()
	if opt.Cache != nil {
		if c, ok := opt.Cache.get(r.path, key, opt.Now()); ok {
			return c, note{}
		}
	}
	if fi, err := os.Stat(filepath.Join(l.common, "FETCH_HEAD")); err == nil {
		st.FetchedAt = fi.ModTime()
	}

	cctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	g := gitRunner{ctx: cctx, bin: opt.Git, dir: r.path}
	n := note{}

	if out, err := g.run("symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		st.Branch = strings.TrimSpace(out)
	}
	if out, err := g.run("config", "--get", "remote.origin.url"); err == nil {
		raw := strings.TrimSpace(out)
		clean, changed := credurl.Strip(raw)
		st.Remote = clean
		if changed {
			n = note{noteCreds}
		}
	}
	if up, err := g.run("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		st.Upstream = strings.TrimSpace(up)
		if out, err := g.run("rev-list", "--left-right", "--count", "HEAD...@{upstream}"); err == nil {
			if a, b, ok := parseCounts(out); ok {
				st.Ahead, st.Behind, st.BehindKnown = a, b, true
			}
		}
	}
	if out, err := g.run("status", "--porcelain=v1", "-z", "--untracked-files=normal"); err == nil {
		st.Dirty, st.Untracked = countStatus(out)
		st.DirtyKnown = true
	}
	if out, err := g.run("log", "-1", "--format=%ct"); err == nil {
		if s, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64); err == nil && s > 0 {
			st.LastCommit = time.Unix(s, 0)
		}
	}
	if cctx.Err() != nil {
		st.Verdict, st.Why = Unknown, "timed out after "+opt.Timeout.String()
		return st, note{noteTimeout}
	}

	var mergedNote string
	merged := false
	if opt.Merged != nil && st.Branch != "" {
		if slug := githubSlug(st.Remote); slug != "" {
			m, err := opt.Merged.IsMerged(slug, st.Branch)
			if err != nil {
				mergedNote = "merge state unread: " + err.Error()
			} else {
				merged = m
			}
		}
	}
	judge(&st, opt.Now(), opt.StaleAfter, merged)
	if mergedNote != "" {
		st.Why += "; " + mergedNote
	}
	if opt.Cache != nil {
		opt.Cache.put(r.path, key, st, opt.Now())
	}
	return st, n
}

// judge sets Verdict and Why from the measured facts. Pure: the tests drive it
// directly. Precedence: work at risk (dirty) first, then unknown (a state that
// cannot be called "current"), then merged, behind, stale, current.
func judge(st *State, now time.Time, staleAfter time.Duration, merged bool) {
	switch {
	case !st.DirtyKnown:
		st.Verdict, st.Why = Unknown, "working tree state could not be read"
	case st.Dirty+st.Untracked > 0:
		st.Verdict = Dirty
		st.Why = fmt.Sprintf("%d changed, %d untracked", st.Dirty, st.Untracked)
	case merged:
		st.Verdict, st.Why = Stale, "branch merged on GitHub"
	case st.Upstream != "" && !st.BehindKnown:
		st.Verdict, st.Why = Unknown, "behind could not be measured against "+st.Upstream
	case st.BehindKnown && st.Behind > 0:
		st.Verdict = Behind
		st.Why = fmt.Sprintf("behind %d of %s", st.Behind, st.Upstream) + asOf(st.FetchedAt, now)
	case !st.LastCommit.IsZero() && now.Sub(st.LastCommit) > staleAfter:
		st.Verdict = Stale
		st.Why = "no commit for " + (now.Sub(st.LastCommit).Round(24 * time.Hour)).String()
	case st.Upstream == "":
		st.Verdict, st.Why = Unknown, "no upstream: behind not measurable"
	default:
		st.Verdict, st.Why = Current, "level with "+st.Upstream+asOf(st.FetchedAt, now)
	}
}

func asOf(fetched, now time.Time) string {
	if fetched.IsZero() {
		return " (never fetched)"
	}
	return " as of a fetch " + now.Sub(fetched).Round(time.Minute).String() + " ago"
}

// parseCounts reads "A\tB" from rev-list --left-right --count.
func parseCounts(s string) (a, b int, ok bool) {
	f := strings.Fields(s)
	n := len(f)
	f = append(f, "", "") // indexing below never panics, whatever n is
	if n != 2 {
		return 0, 0, false
	}
	x, err1 := strconv.Atoi(f[0])
	y, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || x < 0 || y < 0 {
		return 0, 0, false
	}
	return x, y, true
}

// countStatus counts porcelain v1 -z records: "??" untracked, "!!" ignored
// (not shown), anything else changed. A rename carries a second NUL field.
func countStatus(s string) (dirty, untracked int) {
	recs := strings.Split(s, "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if len(r) < 3 {
			continue
		}
		switch r[:2] {
		case "??":
			untracked++
		case "!!":
		default:
			dirty++
			if r[0] == 'R' || r[0] == 'C' || r[1] == 'R' || r[1] == 'C' {
				i++ // the origin path
			}
		}
	}
	return dirty, untracked
}

// githubSlug returns "owner/name" for a github.com remote, "" otherwise.
func githubSlug(u string) string {
	for _, p := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if rest, ok := strings.CutPrefix(u, p); ok {
			rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
			if parts := strings.Split(rest, "/"); len(parts) == 2 && parts[0] != "" && parts[1] != "" {
				return rest
			}
		}
	}
	return ""
}

type gitRunner struct {
	ctx context.Context
	bin string
	dir string
}

// env drops every inherited GIT_* (a GIT_DIR or GIT_CONFIG_* in the caller's
// environment must not steer the scan) and pins the safe ones.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "LC_ALL=C")
}

func (g gitRunner) run(args ...string) (string, error) {
	full := append([]string{
		"-C", g.dir,
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"--attr-source=" + emptyTree,
	}, args...)
	cmd := exec.CommandContext(g.ctx, g.bin, full...)
	cmd.Env = gitEnv()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Stdin = nil
	// A grandchild (a filter, a wrapper) may keep the pipes open after git
	// is killed: bound the wait for them too.
	cmd.WaitDelay = 200 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if g.ctx.Err() != nil {
			return "", g.ctx.Err()
		}
		return "", errors.New(strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Cache remembers a judgement while the mtimes of HEAD, the index, the HEAD
// reflog, FETCH_HEAD and packed-refs are unchanged, and for at most MaxAge
// (default 2 minutes): an edit to a tracked file touches none of those files,
// so the age bound is what lets a clean tree turn dirty in the next scan.
type Cache struct {
	MaxAge time.Duration
	mu     sync.Mutex
	m      map[string]cached
}

type cached struct {
	key string
	at  time.Time
	st  State
}

func (c *Cache) get(path, key string, now time.Time) (State, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[path]
	age := c.MaxAge
	if age <= 0 {
		age = 2 * time.Minute
	}
	if !ok || e.key != key || now.Sub(e.at) > age || now.Before(e.at) {
		return State{}, false
	}
	return e.st, true
}

func (c *Cache) put(path, key string, st State, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]cached{}
	}
	c.m[path] = cached{key: key, at: now, st: st}
}
