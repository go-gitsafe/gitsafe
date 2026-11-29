package clonestate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func needGit(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures use sh")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
}

// git runs the real git in dir with an identity and without the host's config.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
		t.Fatal(err)
	}
}

// world is a root holding origin.git (bare) and a clone "a" that tracks it.
type world struct {
	root, origin, a string
}

func newWorld(t *testing.T) world {
	t.Helper()
	needGit(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{root: root, origin: filepath.Join(root, "origin.git"), a: filepath.Join(root, "a")}
	git(t, root, "init", "-q", "--bare", "-b", "main", w.origin)
	git(t, root, "clone", "-q", w.origin, w.a)
	write(t, filepath.Join(w.a, "f.txt"), "one\n")
	git(t, w.a, "add", "f.txt")
	git(t, w.a, "commit", "-q", "-m", "one")
	git(t, w.a, "push", "-q", "-u", "origin", "HEAD:main")
	git(t, w.a, "fetch", "-q")
	return w
}

// scanOne scans the root and returns the state of path, failing if absent.
func scanOne(t *testing.T, root, path string, opt Options) (State, Unread) {
	t.Helper()
	sts, un, err := Scan(context.Background(), root, opt)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sts {
		if s.Path == path {
			return s, un
		}
	}
	t.Fatalf("no state for %s in %+v", path, sts)
	return State{}, un
}

func TestCurrent(t *testing.T) {
	w := newWorld(t)
	s, _ := scanOne(t, w.root, w.a, Options{})
	if s.Verdict != Current || !s.BehindKnown || s.Behind != 0 || s.Branch != "main" || s.Kind != KindClone {
		t.Fatalf("%+v", s)
	}
	if s.FetchedAt.IsZero() || s.LastCommit.IsZero() || !s.DirtyKnown {
		t.Fatalf("facts missing: %+v", s)
	}
}

func TestBehind(t *testing.T) {
	w := newWorld(t)
	b := filepath.Join(w.root, "b")
	git(t, w.root, "clone", "-q", w.origin, b)
	write(t, filepath.Join(b, "g.txt"), "two\n")
	git(t, b, "add", "g.txt")
	git(t, b, "commit", "-q", "-m", "two")
	git(t, b, "push", "-q")
	git(t, w.a, "fetch", "-q")
	s, _ := scanOne(t, w.root, w.a, Options{})
	if s.Verdict != Behind || s.Behind != 1 || s.Ahead != 0 || !s.BehindKnown {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(s.Why, "behind 1") {
		t.Fatal(s.Why)
	}
}

func TestDirtyBeatsBehind(t *testing.T) {
	w := newWorld(t)
	write(t, filepath.Join(w.a, "f.txt"), "changed\n")
	write(t, filepath.Join(w.a, "new.txt"), "x\n")
	s, _ := scanOne(t, w.root, w.a, Options{})
	if s.Verdict != Dirty || s.Dirty != 1 || s.Untracked != 1 || !s.DirtyKnown {
		t.Fatalf("%+v", s)
	}
}

// Defect 2 of internal/checkout: a linked worktree has no .git directory, so
// its fetch age must come from the common dir.
func TestLinkedWorktreeFetchAge(t *testing.T) {
	w := newWorld(t)
	wt := filepath.Join(w.root, "wt")
	git(t, w.a, "worktree", "add", "-q", "-b", "topic", wt, "main")
	git(t, wt, "branch", "-q", "-u", "origin/main")
	s, _ := scanOne(t, w.root, wt, Options{})
	if s.Kind != KindWorktree {
		t.Fatalf("kind %q", s.Kind)
	}
	if s.FetchedAt.IsZero() {
		t.Fatalf("fetch age lost for a linked worktree: %+v", s)
	}
	if s.Verdict != Current || s.Branch != "topic" {
		t.Fatalf("%+v", s)
	}
	main, _ := scanOne(t, w.root, w.a, Options{})
	if !s.FetchedAt.Equal(main.FetchedAt) {
		t.Fatalf("worktree %v and its clone %v must share FETCH_HEAD", s.FetchedAt, main.FetchedAt)
	}
}

func TestOrphanWorktree(t *testing.T) {
	w := newWorld(t)
	wt := filepath.Join(w.root, "wt")
	git(t, w.a, "worktree", "add", "-q", "-b", "topic", wt, "main")
	if err := os.RemoveAll(filepath.Join(w.a, ".git", "worktrees")); err != nil {
		t.Fatal(err)
	}
	s, _ := scanOne(t, w.root, wt, Options{})
	if s.Verdict != OrphanWorktree || s.Kind != KindWorktree {
		t.Fatalf("%+v", s)
	}
}

// wrapGit writes a git that runs `pre` (sh) before the real one.
func wrapGit(t *testing.T, pre string) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "git")
	write(t, p, "#!/bin/sh\n"+pre+"\nexec "+real+" \"$@\"\n")
	return p
}

// Defect 1 of internal/checkout: a failing rev-list read as "0 behind".
func TestRevListFailureIsUnknown(t *testing.T) {
	w := newWorld(t)
	g := wrapGit(t, `case "$*" in *rev-list*) echo "fatal: bad object" >&2; exit 128;; esac`)
	s, _ := scanOne(t, w.root, w.a, Options{Git: g})
	if s.BehindKnown || s.Verdict != Unknown {
		t.Fatalf("an unmeasured behind must be unknown, got %+v", s)
	}
	if s.Behind != 0 {
		t.Fatal("the zero must not be mistaken for a measurement")
	}
	if !strings.Contains(s.Why, "could not be measured") {
		t.Fatal(s.Why)
	}
}

func TestNoUpstreamIsUnknown(t *testing.T) {
	w := newWorld(t)
	git(t, w.a, "checkout", "-q", "-b", "local-only")
	s, _ := scanOne(t, w.root, w.a, Options{})
	if s.Verdict != Unknown || s.BehindKnown || s.Upstream != "" {
		t.Fatalf("%+v", s)
	}
}

func TestSymlinkEscapingRootIsRefusedAndCounted(t *testing.T) {
	w := newWorld(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, outside, "init", "-q", "secret")
	link := filepath.Join(w.root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	sts, un, err := Scan(context.Background(), w.root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sts {
		if strings.HasPrefix(s.Path, outside) || strings.Contains(s.Path, "secret") {
			t.Fatalf("followed a link out of the root: %s", s.Path)
		}
	}
	if len(un.Escaped) != 1 || un.Escaped[0] != link {
		t.Fatalf("Escaped = %v", un.Escaped)
	}
}

func TestGitFileOutsideRootIsRefused(t *testing.T) {
	needGit(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, filepath.Join(root, "wt", ".git"), "gitdir: "+outside+"\n")
	s, un := scanOne(t, root, filepath.Join(root, "wt"), Options{})
	if s.Verdict != Unknown || len(un.Escaped) != 1 {
		t.Fatalf("%+v %+v", s, un)
	}
}

func TestDotGitSymlinkIsRefused(t *testing.T) {
	needGit(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(root, "r"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "r", ".git")); err != nil {
		t.Fatal(err)
	}
	sts, un, err := Scan(context.Background(), root, Options{})
	if err != nil || len(sts) != 0 || len(un.Escaped) != 1 {
		t.Fatalf("%v %v %+v", err, sts, un)
	}
}

// A repository's own config must not run anything: fsmonitor and a clean
// filter named by the tree are the two ways `git status` would.
func TestHostileConfigDoesNotRun(t *testing.T) {
	w := newWorld(t)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(t.TempDir(), "hook.sh")
	write(t, hook, "#!/bin/sh\necho x >> "+marker+"\ncat\n")
	git(t, w.a, "config", "core.fsmonitor", hook)
	git(t, w.a, "config", "filter.x.clean", hook)
	write(t, filepath.Join(w.a, ".gitattributes"), "* filter=x\n")
	git(t, w.a, "add", ".gitattributes")
	git(t, w.a, "commit", "-q", "-m", "attrs")
	write(t, filepath.Join(w.a, "f.txt"), "edited\n") // stat-dirty: a clean filter would run
	_ = os.Remove(marker)

	// Control: plain git status in this repo does run the hook, so the
	// assertion below can fail.
	cmd := exec.Command("git", "-C", w.a, "status", "--porcelain")
	cmd.Env = cleanEnv()
	_ = cmd.Run()
	if _, err := os.Stat(marker); err != nil {
		t.Skip("this git does not run the fixture hook; nothing to prove")
	}
	_ = os.Remove(marker)

	s, _ := scanOne(t, w.root, w.a, Options{})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the scan executed a command named by the repository")
	}
	if s.Dirty != 1 {
		t.Fatalf("the edit must still be seen: %+v", s)
	}
}

func TestInheritedGitEnvDoesNotSteer(t *testing.T) {
	w := newWorld(t)
	other := filepath.Join(w.root, "other")
	git(t, w.root, "init", "-q", "-b", "elsewhere", other)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	s, _ := scanOne(t, w.root, w.a, Options{})
	if s.Branch != "main" || s.Verdict != Current {
		t.Fatalf("GIT_DIR steered the scan: %+v", s)
	}
}

func TestCredentialsInRemoteAreStrippedAndCounted(t *testing.T) {
	w := newWorld(t)
	git(t, w.a, "remote", "set-url", "origin", "https://someone:hunter2@example.invalid/o/r.git")
	s, un := scanOne(t, w.root, w.a, Options{})
	if strings.Contains(s.Remote, "hunter2") || strings.Contains(s.Remote, "someone") {
		t.Fatalf("credentials kept: %q", s.Remote)
	}
	if len(un.CredentialURLs) != 1 || un.CredentialURLs[0] != w.a {
		t.Fatalf("%v", un.CredentialURLs)
	}
}

func TestTimeoutIsUnknownAndCounted(t *testing.T) {
	w := newWorld(t)
	g := wrapGit(t, "sleep 5")
	start := time.Now()
	s, un := scanOne(t, w.root, w.a, Options{Git: g, Timeout: 300 * time.Millisecond})
	if s.Verdict != Unknown || len(un.TimedOut) != 1 {
		t.Fatalf("%+v %+v", s, un)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("the per-repo timeout did not bound the scan")
	}
}

type fakeMerged struct {
	m    bool
	err  error
	seen []string
}

func (f *fakeMerged) IsMerged(repo, branch string) (bool, error) {
	f.seen = append(f.seen, repo+"@"+branch)
	return f.m, f.err
}

func TestMergedSeam(t *testing.T) {
	w := newWorld(t)
	git(t, w.a, "remote", "set-url", "origin", "git@github.com:acme/widgets.git")
	f := &fakeMerged{m: true}
	s, _ := scanOne(t, w.root, w.a, Options{Merged: f})
	if s.Verdict != Stale || len(f.seen) != 1 || f.seen[0] != "acme/widgets@main" {
		t.Fatalf("%+v %v", s, f.seen)
	}
	f = &fakeMerged{err: errors.New("no budget")}
	s, _ = scanOne(t, w.root, w.a, Options{Merged: f})
	if s.Verdict != Current || !strings.Contains(s.Why, "merge state unread: no budget") {
		t.Fatalf("an unread merge state must not change the verdict: %+v", s)
	}
	// nil seam, or a non-GitHub remote: never asked.
	git(t, w.a, "remote", "set-url", "origin", w.origin)
	f = &fakeMerged{m: true}
	s, _ = scanOne(t, w.root, w.a, Options{Merged: f})
	if len(f.seen) != 0 || s.Verdict != Current {
		t.Fatalf("%+v %v", s, f.seen)
	}
}

func TestCacheSkipsUnchangedRepoUntilItChangesOrExpires(t *testing.T) {
	w := newWorld(t)
	log := filepath.Join(t.TempDir(), "calls")
	g := wrapGit(t, "echo x >> "+log)
	now := time.Now()
	c := &Cache{MaxAge: time.Minute}
	opt := Options{Git: g, Cache: c, Now: func() time.Time { return now }}
	scanOne(t, w.root, w.a, opt)
	calls := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "x")
	}
	first := calls()
	if first == 0 {
		t.Fatal("no git call counted")
	}
	scanOne(t, w.root, w.a, opt)
	if calls() != first {
		t.Fatalf("an unchanged repo cost %d more git calls", calls()-first)
	}
	// A commit moves HEAD's reflog: re-read.
	write(t, filepath.Join(w.a, "h.txt"), "h\n")
	git(t, w.a, "add", "h.txt")
	git(t, w.a, "commit", "-q", "-m", "h")
	now = now.Add(time.Second)
	s, _ := scanOne(t, w.root, w.a, opt)
	if calls() == first || s.Ahead != 1 {
		t.Fatalf("a new commit was served from the cache: %+v", s)
	}
	// Unchanged again, then expired.
	n := calls()
	scanOne(t, w.root, w.a, opt)
	if calls() != n {
		t.Fatal("not cached")
	}
	now = now.Add(2 * time.Minute)
	scanOne(t, w.root, w.a, opt)
	if calls() == n {
		t.Fatal("the age bound did not expire the entry")
	}
}

func TestCacheClockGoingBackwardsMisses(t *testing.T) {
	c := &Cache{}
	now := time.Now()
	c.put("p", "k", State{Path: "p"}, now)
	if _, ok := c.get("p", "k", now.Add(-time.Hour)); ok {
		t.Fatal("an entry from the future was served")
	}
	if _, ok := c.get("p", "k", now.Add(time.Second)); !ok {
		t.Fatal("fresh entry missed")
	}
	if _, ok := c.get("p", "other", now); ok {
		t.Fatal("key mismatch served")
	}
	if _, ok := c.get("p", "k", now.Add(2*time.Minute+time.Second)); ok {
		t.Fatal("default age bound is 2 minutes")
	}
	if _, ok := c.get("p", "k", now.Add(2*time.Minute)); !ok {
		t.Fatal("exactly at the bound is still fresh")
	}
}

func TestCapsAndLimits(t *testing.T) {
	w := newWorld(t)
	git(t, w.root, "clone", "-q", w.origin, filepath.Join(w.root, "c"))
	sts, un, err := Scan(context.Background(), w.root, Options{MaxRepos: 1})
	if err != nil || len(sts) != 1 || !un.Capped {
		t.Fatalf("%v %v %+v", err, sts, un)
	}
	// Depth: a repo 3 levels down is invisible at MaxDepth 2.
	deep := filepath.Join(w.root, "x", "y", "z")
	git(t, w.root, "clone", "-q", w.origin, deep)
	sts, _, _ = Scan(context.Background(), w.root, Options{MaxDepth: 2})
	for _, s := range sts {
		if s.Path == deep {
			t.Fatal("MaxDepth ignored")
		}
	}
	sts, _, _ = Scan(context.Background(), w.root, Options{MaxDepth: 3})
	found := false
	for _, s := range sts {
		found = found || s.Path == deep
	}
	if !found {
		t.Fatal("MaxDepth 3 must reach three levels")
	}
}

func TestNormClampsConcurrency(t *testing.T) {
	if got := (Options{}).norm().Concurrency; got != 4 {
		t.Fatalf("default %d", got)
	}
	if got := (Options{Concurrency: 1000}).norm().Concurrency; got != 16 {
		t.Fatalf("cap %d", got)
	}
	if got := (Options{Concurrency: -3}).norm().Concurrency; got != 4 {
		t.Fatalf("negative %d", got)
	}
}

func TestScanRefusals(t *testing.T) {
	if _, _, err := Scan(context.Background(), "relative", Options{}); err == nil {
		t.Fatal("relative root")
	}
	if _, _, err := Scan(context.Background(), filepath.Join(t.TempDir(), "missing"), Options{}); err == nil {
		t.Fatal("missing root")
	}
	f := filepath.Join(t.TempDir(), "file")
	write(t, f, "x")
	if _, _, err := Scan(context.Background(), f, Options{}); err == nil {
		t.Fatal("file root")
	}
	if _, _, err := Scan(context.Background(), t.TempDir(), Options{Git: "no-such-git-binary"}); err == nil {
		t.Fatal("missing git")
	}
}

func TestJudgeTable(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	base := State{DirtyKnown: true, BehindKnown: true, Upstream: "origin/main", LastCommit: now.Add(-day), FetchedAt: now.Add(-time.Hour)}
	for _, c := range []struct {
		name   string
		mod    func(*State)
		merged bool
		want   string
	}{
		{"current", func(s *State) {}, false, Current},
		{"behind", func(s *State) { s.Behind = 1 }, false, Behind},
		{"ahead only is current", func(s *State) { s.Ahead = 3 }, false, Current},
		{"dirty", func(s *State) { s.Dirty = 1 }, false, Dirty},
		{"untracked", func(s *State) { s.Untracked = 1 }, false, Dirty},
		{"dirty beats behind", func(s *State) { s.Dirty, s.Behind = 1, 9 }, false, Dirty},
		{"dirty beats merged", func(s *State) { s.Dirty = 1 }, true, Dirty},
		{"merged", func(s *State) {}, true, Stale},
		{"dirty unknown", func(s *State) { s.DirtyKnown = false }, false, Unknown},
		{"behind unknown", func(s *State) { s.BehindKnown = false }, false, Unknown},
		{"no upstream", func(s *State) { s.Upstream, s.BehindKnown = "", false }, false, Unknown},
		{"stale", func(s *State) { s.LastCommit = now.Add(-91 * day) }, false, Stale},
		{"90 days is not stale", func(s *State) { s.LastCommit = now.Add(-90 * day) }, false, Current},
		{"behind beats stale", func(s *State) { s.Behind = 2; s.LastCommit = now.Add(-200 * day) }, false, Behind},
		{"never fetched", func(s *State) { s.FetchedAt = time.Time{} }, false, Current},
	} {
		s := base
		c.mod(&s)
		judge(&s, now, 90*day, c.merged)
		if s.Verdict != c.want {
			t.Errorf("%s: got %s (%s), want %s", c.name, s.Verdict, s.Why, c.want)
		}
		if s.Why == "" {
			t.Errorf("%s: no reason", c.name)
		}
	}
	s := base
	s.FetchedAt = time.Time{}
	judge(&s, now, 90*day, false)
	if !strings.Contains(s.Why, "never fetched") {
		t.Fatal(s.Why)
	}
}

func TestParsers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want [3]int
	}{
		{"1 2 3", [3]int{0, 0, 0}}, {"3\t4\n", [3]int{3, 4, 1}}, {"0 0", [3]int{0, 0, 1}},
		{"", [3]int{0, 0, 0}}, {"1", [3]int{0, 0, 0}}, {"a b", [3]int{0, 0, 0}},
		{"1 b", [3]int{0, 0, 0}}, {"a 1", [3]int{0, 0, 0}},
		{"-1 2", [3]int{0, 0, 0}}, {"2 -1", [3]int{0, 0, 0}},
	} {
		a, b, ok := parseCounts(c.in)
		got := [3]int{a, b, 0}
		if ok {
			got[2] = 1
		}
		if got != c.want {
			t.Errorf("parseCounts(%q) = %v want %v", c.in, got, c.want)
		}
	}
	d, u := countStatus(" M a\x00?? b\x00R  new\x00old\x00!! ig\x00A  c\x00?? d\x00")
	if d != 3 || u != 2 {
		t.Fatalf("countStatus = %d, %d", d, u)
	}
	if d, u := countStatus(""); d != 0 || u != 0 {
		t.Fatal("empty")
	}
	for in, want := range map[string]string{
		"https://github.com/a/b.git":     "a/b",
		"https://github.com/a/b":         "a/b",
		"https://github.com/a/b/":        "a/b",
		"git@github.com:a/b.git":         "a/b",
		"ssh://git@github.com/a/b.git":   "a/b",
		"https://github.com/a/b/c":       "",
		"https://github.com/a":           "",
		"https://github.com//b":          "",
		"https://gitlab.com/a/b.git":     "",
		"https://github.com.evil.io/a/b": "",
		"":                               "",
	} {
		if got := githubSlug(in); got != want {
			t.Errorf("githubSlug(%q) = %q want %q", in, got, want)
		}
	}
}

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		root, p string
		want    bool
	}{
		{"/r", "/r", true}, {"/r", "/r/a", true}, {"/r", "/r/a/b", true},
		{"/r", "/rr", false}, {"/r", "/", false}, {"/r", "/x/r", false}, {"/r/a", "/r", false},
	} {
		if got := within(c.root, c.p); got != c.want {
			t.Errorf("within(%q,%q) = %v", c.root, c.p, got)
		}
	}
}

func TestEnvDropsGitVars(t *testing.T) {
	t.Setenv("GIT_DIR", "/nope")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	env := gitEnv()
	seen := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") {
			seen[k] = v
		}
	}
	if _, ok := seen["GIT_DIR"]; ok {
		t.Fatal("GIT_DIR inherited")
	}
	if _, ok := seen["GIT_CONFIG_COUNT"]; ok {
		t.Fatal("GIT_CONFIG_COUNT inherited")
	}
	if seen["GIT_OPTIONAL_LOCKS"] != "0" {
		t.Fatal("optional locks not disabled")
	}
}

func TestRelativeRootIsRefusedEvenWhenItExists(t *testing.T) {
	_, _, err := Scan(context.Background(), ".", Options{})
	if err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("%v", err)
	}
}

func TestRootErrorsAreTold(t *testing.T) {
	_, _, err := Scan(context.Background(), filepath.Join(t.TempDir(), "missing"), Options{})
	if err == nil || !strings.Contains(err.Error(), "clonestate: root:") {
		t.Fatalf("a missing root must say so: %v", err)
	}
	f := filepath.Join(t.TempDir(), "file")
	write(t, f, "x")
	_, _, err = Scan(context.Background(), f, Options{})
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("%v", err)
	}
}

func TestUnreadableDirectoryIsCounted(t *testing.T) {
	needGit(t)
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	d := filepath.Join(root, "closed")
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
	_, un, err := Scan(context.Background(), root, Options{})
	if err != nil || len(un.Failed) != 1 || !strings.HasPrefix(un.Failed[0], d+": ") {
		t.Fatalf("%v %+v", err, un)
	}
}

func TestReadLayoutOrphanReasons(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	wt := filepath.Join(root, "wt")
	write(t, filepath.Join(wt, ".git"), "this is not a pointer\n")
	l := readLayout(root, repo{path: wt, gitFile: true})
	if !l.orphan || l.orphanWhy != "malformed .git file" || !l.worktree {
		t.Fatalf("%+v", l)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(filepath.Join(wt, ".git"), 0); err != nil {
			t.Fatal(err)
		}
		l = readLayout(root, repo{path: wt, gitFile: true})
		if !l.orphan || l.orphanWhy != "unreadable .git file" {
			t.Fatalf("%+v", l)
		}
	}
	write(t, filepath.Join(root, "gone", ".git"), "gitdir: "+filepath.Join(root, "nowhere")+"\n")
	l = readLayout(root, repo{path: filepath.Join(root, "gone"), gitFile: true})
	if !l.orphan || !strings.Contains(l.orphanWhy, "git dir is gone") {
		t.Fatalf("%+v", l)
	}
}

func TestReadLayoutCommonDir(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	gd := filepath.Join(root, "main", ".git", "worktrees", "wt")
	write(t, filepath.Join(gd, "commondir"), "../..\n")
	wt := filepath.Join(root, "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+gd+"\n")
	l := readLayout(root, repo{path: wt, gitFile: true})
	if l.orphan || l.escaped || l.common != filepath.Join(root, "main", ".git") || l.gitdir != gd {
		t.Fatalf("%+v", l)
	}
	// commondir naming a missing dir: orphan.
	write(t, filepath.Join(gd, "commondir"), "../../../missing\n")
	l = readLayout(root, repo{path: wt, gitFile: true})
	if !l.orphan {
		t.Fatalf("%+v", l)
	}
	// commondir leaving the root: refused.
	out, _ := filepath.EvalSymlinks(t.TempDir())
	write(t, filepath.Join(gd, "commondir"), out+"\n")
	l = readLayout(root, repo{path: wt, gitFile: true})
	if !l.escaped {
		t.Fatalf("%+v", l)
	}
}

func TestReadSmall(t *testing.T) {
	d := t.TempDir()
	if _, err := readSmall(filepath.Join(d, "missing")); err == nil {
		t.Fatal("missing file read")
	}
	write(t, filepath.Join(d, "empty"), "")
	if b, err := readSmall(filepath.Join(d, "empty")); err == nil {
		t.Fatalf("an empty file is not a pointer: %q", b)
	}
	write(t, filepath.Join(d, "ok"), "abc")
	if b, err := readSmall(filepath.Join(d, "ok")); err != nil || string(b) != "abc" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestRunnerErrors(t *testing.T) {
	needGit(t)
	w := newWorld(t)
	r := gitRunner{ctx: context.Background(), bin: "git", dir: w.a}
	if out, err := r.run("rev-parse", "--verify", "-q", "HEAD"); err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("%q %v", out, err)
	}
	_, err := r.run("rev-parse", "--verify", "no-such-ref-here")
	if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "fatal") {
		t.Fatalf("a failing git must return its stderr: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.ctx = ctx
	_, err = r.run("rev-parse", "--verify", "no-such-ref-here")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled run must say so: %v", err)
	}
}

// Three fields is not a count pair, whatever the first two parse to.
func TestParseCountsRejectsExtraField(t *testing.T) {
	if a, b, ok := parseCounts("1 2 3"); ok || a != 0 || b != 0 {
		t.Fatalf("%d %d %v", a, b, ok)
	}
}
