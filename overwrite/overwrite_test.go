package overwrite

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// asked runs check with a state function that calls every file unsaved, and
// returns the finding with the paths it was asked about.
func asked(cmd string) (Finding, []string) {
	var paths []string
	f := check(cmd, "/r", "/home/me", func(p string) (bool, error) {
		paths = append(paths, p)
		return true, nil
	})
	return f, paths
}

// Every spelling that puts a version from git in a file is asked about, under
// the path the shell would write.
func TestTargets(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{`git show main:a.go > a.go`, "/r/a.go"},
		{`git show main:a.go >| a.go`, "/r/a.go"},
		{`git show main:a.go &> a.go`, "/r/a.go"},
		{`git show main:a.go &>| a.go`, "/r/a.go"},
		{`git show main:a.go >& a.go`, "/r/a.go"},
		{`git show main:a.go 2> a.go`, "/r/a.go"},
		{`> a.go git show main:a.go`, "/r/a.go"},
		{`git cat-file blob main:a.go > a.go`, "/r/a.go"},
		{`git cat-file -p main:a.go > /x/a.go`, "/x/a.go"},
		{`/usr/bin/git show main:a.go > a.go`, "/r/a.go"},
		{`git -C /other show main:a.go > a.go`, "/r/a.go"},
		{`git -c a.b=c --no-pager show main:a.go > a.go`, "/r/a.go"},
		{`git --git-dir /g --work-tree /w --namespace n show main:a.go > a.go`, "/r/a.go"},
		{`command git show main:a.go > a.go`, "/r/a.go"},
		{`timeout 5 git show main:a.go > a.go`, "/r/a.go"},
		{`brief -n 5 -- git show main:a.go > a.go`, "/r/a.go"},
		{`LC_ALL=C git show main:a.go > a.go`, "/r/a.go"},
		{`GITSAFE_ALLOW_DISCARD=0 git show main:a.go > a.go`, "/r/a.go"},
		{`GITSAFE_ALLOW_DISCARD= git show main:a.go > a.go`, "/r/a.go"},
		// where the shell is
		{`cd js && git show main:js/a.go > a.go`, "/r/js/a.go"},
		{`cd -P js; git show main:js/a.go > a.go`, "/r/js/a.go"},
		{`cd -- js; git show main:js/a.go > a.go`, "/r/js/a.go"},
		{`cd; git show main:a.go > a.go`, "/home/me/a.go"},
		{`cd /x/y && cd .. && git show main:a.go > a.go`, "/x/a.go"},
		{`(cd js); git show main:a.go > a.go`, "/r/a.go"},
		{`(cd js; if true; then :); git show main:a.go > a.go`, "/r/a.go"}, // the ) ends the if as well
		{`cd js | true; git show main:a.go > a.go`, "/r/a.go"},
		{`cd "$X" && git show main:a.go > /r/a.go`, "/r/a.go"},
		// how the name is written
		{`git show main:a.go > "a b.go"`, "/r/a b.go"},
		{`git show main:a.go > 'a b.go'`, "/r/a b.go"},
		{`git show main:a.go > a\ b.go`, "/r/a b.go"},
		{`git show main:a.go > "a\ b.go"`, `/r/a\ b.go`},
		{`git show main:a.go > "a\$b.go"`, "/r/a$b.go"},
		{"git show main:a.go > a\\\nb.go", "/r/ab.go"},
		{"git show main:a.go > \"a\\\nb.go\"", "/r/ab.go"},
		{`git show main:a.go > ~/a.go`, "/home/me/a.go"},
		{`git show main:a.go > "$HOME/a.go"`, "/home/me/a.go"},
		{`git show main:a.go > ${HOME}/a.go`, "/home/me/a.go"},
		{`cd js; git show main:a.go > $PWD/a.go`, "/r/js/a.go"},
		{`cd js; git show main:a.go > "${PWD}/a.go"`, "/r/js/a.go"},
		// where the output goes on its way
		{`git show main:a.go | gofmt > a.go`, "/r/a.go"},
		{`git show main:a.go | gofmt | cat > a.go`, "/r/a.go"},
		{`git show main:a.go |& cat > a.go`, "/r/a.go"},
		{`git show main:a.go | (cat > a.go)`, "/r/a.go"},
		{`git show main:a.go | { cat; } > a.go`, "/r/a.go"},
		{`git show main:a.go | tee a.go`, "/r/a.go"},
		{`git show main:a.go | tee -i -- a.go`, "/r/a.go"},
		{`git show main:a.go | /usr/bin/tee a.go`, "/r/a.go"},
		{`git show main:a.go | [[ -n x ]] > a.go`, "/r/a.go"},
		{`git show main:a.go | [[ b > c ]]> a.go`, "/r/a.go"},
		{`git show main:a.go | [[ -n x ]] 1> a.go`, "/r/a.go"},
		{`git show main:a.go | [[ -n x ]] 2>&1 > a.go`, "/r/a.go"},
		{`{ echo x; git show main:a.go; } > a.go`, "/r/a.go"},
		{`(git show main:a.go) > a.go`, "/r/a.go"},
		// where the statement stands
		{`if true; then git show main:a.go > a.go; fi`, "/r/a.go"},
		{`for i in 1; do git show main:a.go > a.go; done`, "/r/a.go"},
		{`cp a.go a.bak && git show main:a.go > a.go`, "/r/a.go"},
		{`echo $(git show main:a.go > a.go)`, "/r/a.go"},
		{`echo "$(cd js; git show main:a.go > a.go)"`, "/r/js/a.go"},
		{`diff <(git show main:a.go > a.go) b`, "/r/a.go"},
		{`git show main:a.go > a.go &`, "/r/a.go"},
		{`shopt -s x; git show main:a.go > a.go; [[ a =~ (b|c) ]]`, "/r/a.go"},
		{`false || git show main:a.go > a.go`, "/r/a.go"},
		{`! git show main:a.go > a.go`, "/r/a.go"},
		{`f() { git show main:a.go > a.go; }; f`, "/r/a.go"},
		{`case x in x) git show main:a.go > a.go;; esac`, "/r/a.go"},
		{`case x in (x) git show main:a.go;; esac > a.go`, "/r/a.go"},
		{`while true; do git show main:a.go; break; done > a.go`, "/r/a.go"},
		{`if true; then git show main:a.go; fi > a.go`, "/r/a.go"},
		{`if true; then if true; then git show main:a.go; fi; fi > a.go`, "/r/a.go"},
		{`{ cd js; }; git show main:a.go > a.go`, "/r/js/a.go"},
		{`{ git show main:a.go } > a.go`, "/r/a.go"},
		{"# it's\ngit show main:a.go > a.go", "/r/a.go"},
		{"cat <<E\nit's > b\nE\ngit show main:a.go > a.go", "/r/a.go"},
		{"git show main:a.go |\n  cat > a.go", "/r/a.go"},
		{"git show main:a.go \\\n  > a.go", "/r/a.go"},
		{"A=$(x) git show main:a.go > a.go", "/r/a.go"},
		{"A=$(( 1 > 2 )); git show main:a.go > a.go", "/r/a.go"},
		{"echo ${a:-${b}}; git show main:a.go > a.go", "/r/a.go"},
		{"echo `date`; git show main:a.go > a.go", "/r/a.go"},
		{"echo \"`date`\"; git show main:a.go > a.go", "/r/a.go"},
		{`git show "main:$(x)" > a.go`, "/r/a.go"},
		{`git show main:a.go <<< x > a.go`, "/r/a.go"},
		{`git show main:a.go >> b > a.go`, "/r/a.go"},
		{`echo "$(git show main:a.go)" > a.go`, "/r/a.go"},
		{`printf %s "$(git show main:a.go)" > a.go`, "/r/a.go"},
		{`cat <(git show main:a.go) > a.go`, "/r/a.go"},
		{`case x in x) git show main:$(x) > a.go;; esac`, "/r/a.go"},
	} {
		f, paths := asked(c.cmd)
		if !f.Found() {
			t.Errorf("%s\n\tnot refused (asked about %q)", c.cmd, paths)
			continue
		}
		if len(paths) != 1 || paths[0] != c.want {
			t.Errorf("%s\n\tasked about %q, want %q", c.cmd, paths, c.want)
		}
	}
}

// What is not a version from git over a file is never even asked about.
func TestNotJudged(t *testing.T) {
	for _, cmd := range []string{
		`git show main:a.go`,
		`git show main:a.go >> a.go`,
		`git show main:a.go &>> a.go`,
		`git show main:a.go 2>&1`,
		`git show main:a.go >&-`,
		`git show main:a.go < a.go`,
		`git show main:a.go | tee -a a.go`,
		`git show main:a.go | tee --append a.go`,
		`git show main:a.go | while read -r l; do [[ $l > a.go ]] && echo x; done`,
		`git show main:a.go | while read -r l; do [[ $l>a.go ]] && echo x; done`,
		`git show main:a.go | tee`,
		`git show main:a.go > "$F"`,
		`git show main:a.go > a$F.go`,
		`git show main:a.go > "$HOME$F"`,
		`git show main:a.go > $(mktemp)`,
		`cd "$X" && git show main:a.go > a.go`,
		`cd - && git show main:a.go > a.go`,
		`cd $X && cd js && git show main:a.go > a.go`,
		`GITSAFE_ALLOW_DISCARD=1 git show main:a.go > a.go`,
		`GITSAFE_ALLOW_DISCARD=1 git show main:a.go | tee a.go`,
		`a-b=1 git show main:a.go > a.go`, // not a variable: the command is `a-b=1`
		`go run ./gen > a.go; git show main:b.go`,
		`git show main:a.go; go run ./gen > a.go`,
		`git show main:a.go | cat; cat b > a.go`,
		`git log show > a.go`,
		`git -C show status > a.go`,
		`git --version > a.go; echo show`,
		`echo git show main:a.go > a.go`,
		`tee a.go < b; git show main:a.go`,
		`git show main:a.go > (`,
		`> a.go; git show main:a.go`,
		`env A=1 > a.go; git show main:a.go`,
		`git show main:a.go > ~you/a.go`,
		`git show main:a.go > $'a.go'`,
		"git show main:a.go > `x`",
		"git show main:a.go > \"`x`\"",
		`git show main:a.go > ${a:-${b}}`,
		`git show main:a.go > "$1"`,
		`git show main:a.go >`,
		`git show main:a.go <> a.go`,
		`git show main:a.go # > a.go`,
		`echo 'git show main:a.go > a.go'`,
		"cat <<'E'\ngit show main:a.go > a.go\nE",
		`git show main:a.go || cat b > a.go`,
		`git show main:a.go & cat b > a.go`,
		`git show main:a.go) > `,
		`cat $(git show main:a.go) > a.go`,
	} {
		if f, paths := asked(cmd); f.Found() || len(paths) != 0 {
			t.Errorf("%s\n\tasked about %q, refused: %v", cmd, paths, f.Found())
		}
	}
}

// Each file tee writes is asked about, and the first refusal is the one told.
func TestEveryTarget(t *testing.T) {
	var paths []string
	f := check(`git show main:a | tee a b > c`, "/r", "", func(p string) (bool, error) {
		paths = append(paths, p)
		return p == "/r/b", nil
	})
	if got := strings.Join(paths, " "); got != "/r/c /r/a /r/b" {
		t.Errorf("asked about %s", got)
	}
	if !strings.Contains(f.Why, "over b,") || f.Match != `tee a b > c` {
		t.Errorf("finding %+v", f)
	}
	paths = nil
	f, paths = asked(`git show main:a > a; git show main:b > b`)
	if len(paths) != 1 || !strings.Contains(f.Why, "over a,") {
		t.Errorf("after a refusal: asked about %q, %+v", paths, f)
	}
}

// With no home directory a ~ or $HOME cannot be told, and is not made up.
func TestNoHome(t *testing.T) {
	for _, cmd := range []string{
		`git show main:a > $HOME/a`,
		`git show main:a > ~/a`,
		`cd && git show main:a > a`,
	} {
		check(cmd, "/r", "", func(p string) (bool, error) {
			t.Errorf("%s: asked about %s", cmd, p)
			return false, nil
		})
	}
}

// An answer git could not give is not a clean file.
func TestUnread(t *testing.T) {
	f := check(`git show main:a > a`, "/r", "", func(string) (bool, error) { return false, errors.New("index is broken") })
	if !strings.Contains(f.Why, "could not be read (index is broken)") || f.Match != `git show main:a > a` {
		t.Errorf("finding %+v", f)
	}
}

// However deep a command nests, it is read in one pass.
func TestDeepNesting(t *testing.T) {
	const deep = MaxCommand / 4
	f, paths := asked(strings.Repeat("$(", deep) + `git show main:a > a` + strings.Repeat(")", deep))
	if !f.Found() || len(paths) != 1 || paths[0] != "/r/a" {
		t.Errorf("asked about %q, refused: %v", paths, f.Found())
	}
}

// A text over the limit is not read.
func TestBounds(t *testing.T) {
	const cmd = `git show main:a > a`
	for name, c := range map[string]struct {
		cmd  string
		want bool
	}{
		"at the length":   {cmd + strings.Repeat(" ", MaxCommand-len(cmd)), true},
		"over the length": {cmd + strings.Repeat(" ", MaxCommand-len(cmd)+1), false},
	} {
		if got := mayInvolve(c.cmd); got != c.want {
			t.Errorf("%s: read = %v, want %v", name, got, c.want)
		}
	}
	if f := Check(`echo x > a`, "/r", ""); f.Found() {
		t.Errorf("a command without git: %+v", f)
	}
}

// repo makes a repository whose tracked file is a.go, one commit old.
func repo(t *testing.T) (dir string, git func(args ...string)) {
	t.Helper()
	dir = t.TempDir()
	git = func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	write(t, dir, "a.go", "one\n")
	write(t, dir, ".gitignore", "ignored\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	return dir, git
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The state git reports decides: only work that is in the file alone is refused.
func TestState(t *testing.T) {
	const cmd = `git show HEAD:a.go > a.go`
	for name, c := range map[string]struct {
		do   func(t *testing.T, dir string, git func(...string))
		cmd  string
		want bool
	}{
		"clean": {func(*testing.T, string, func(...string)) {}, cmd, false},
		"modified": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "a.go", "two\n")
		}, cmd, true},
		"modified, the command over the length": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "a.go", "two\n")
		}, cmd + strings.Repeat(" ", MaxCommand), false},
		"staged": {func(t *testing.T, dir string, git func(...string)) {
			write(t, dir, "a.go", "two\n")
			git("add", "a.go")
		}, cmd, false},
		"staged, then modified": {func(t *testing.T, dir string, git func(...string)) {
			write(t, dir, "a.go", "two\n")
			git("add", "a.go")
			write(t, dir, "a.go", "three\n")
		}, cmd, true},
		"added with -N": {func(t *testing.T, dir string, git func(...string)) {
			write(t, dir, "new.go", "new\n")
			git("add", "-N", "new.go")
		}, `git show HEAD:a.go > new.go`, true},
		"untracked": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "new.go", "new\n")
		}, `git show HEAD:a.go > new.go`, false},
		"ignored": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "ignored", "new\n")
		}, `git show HEAD:a.go > ignored`, false},
		"another file modified": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "a.go", "two\n")
		}, `git show HEAD:a.go > b.go`, false},
		"deleted": {func(t *testing.T, dir string, _ func(...string)) {
			if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
				t.Fatal(err)
			}
		}, cmd, false},
		"a directory": {func(t *testing.T, dir string, _ func(...string)) {
			if err := os.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, `git show HEAD:a.go > d`, false},
		"a directory holding a modified file": {func(t *testing.T, dir string, git func(...string)) {
			if err := os.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, dir, "d/f.go", "one\n")
			git("add", "d")
			git("commit", "-q", "-m", "two")
			write(t, dir, "d/f.go", "two\n")
		}, `git show HEAD:a.go > d`, false},
		"through a link": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "a.go", "two\n")
			if err := os.Symlink("a.go", filepath.Join(dir, "link")); err != nil {
				t.Skip(err)
			}
		}, `git show HEAD:a.go > link`, true},
		"a name git would read as a pattern": {func(t *testing.T, dir string, _ func(...string)) {
			write(t, dir, "a.go", "two\n")
			write(t, dir, "[a].go", "untracked\n")
		}, `git show HEAD:a.go > '[a].go'`, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir, git := repo(t)
			c.do(t, dir, git)
			f := Check(c.cmd, dir, "")
			if f.Found() != c.want {
				t.Errorf("refused = %v, want %v: %s", f.Found(), c.want, f.Why)
			}
			if c.want && !strings.Contains(f.Why, "neither staged nor committed") {
				t.Errorf("refused for another reason: %s", f.Why)
			}
		})
	}
}

// Outside a repository git holds nothing the file could differ from.
func TestOutsideARepository(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	write(t, dir, "a.go", "one\n")
	if f := Check(`git show main:a.go > a.go`, dir, ""); f.Found() {
		t.Errorf("refused: %s", f.Why)
	}
}

// Inside the git directory there is no work tree to lose work from.
func TestInsideTheGitDirectory(t *testing.T) {
	dir, _ := repo(t)
	if f := Check(`git show HEAD:a.go > .git/description`, dir, ""); f.Found() {
		t.Errorf("refused: %s", f.Why)
	}
}

// A repository git cannot read is refused, not taken for a clean one.
func TestBrokenRepository(t *testing.T) {
	dir, _ := repo(t)
	write(t, filepath.Join(dir, ".git"), "index", "not an index")
	if f := Check(`git show HEAD:a.go > a.go`, dir, ""); !strings.Contains(f.Why, "could not be read") {
		t.Errorf("finding %+v", f)
	}
}

// Git says "not a git repository" of these too, and they are not outside one.
func TestRepositoryGitCannotFind(t *testing.T) {
	refused := func(t *testing.T, dir string) {
		t.Helper()
		if f := Check(`git show main:a.go > a.go`, dir, ""); !strings.Contains(f.Why, "could not be read") {
			t.Errorf("finding %+v", f)
		}
	}
	t.Run("a worktree whose entry was pruned", func(t *testing.T) {
		dir, git := repo(t)
		tree := filepath.Join(t.TempDir(), "tree")
		git("worktree", "add", "-q", "--detach", tree)
		write(t, tree, "a.go", "two\n")
		if err := os.RemoveAll(filepath.Join(dir, ".git", "worktrees")); err != nil {
			t.Fatal(err)
		}
		refused(t, tree)
	})
	t.Run("an empty .git above the file", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, sub, "a.go", "one\n")
		refused(t, sub)
	})
	t.Run("GIT_DIR names nothing", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("GIT_DIR", filepath.Join(dir, "missing"))
		write(t, dir, "a.go", "one\n")
		refused(t, dir)
	})
}

// A filter that git started outlives it, and must not hold the answer back.
func TestSlowFilter(t *testing.T) {
	dir, git := repo(t)
	write(t, dir, ".gitattributes", "a.go filter=slow\n")
	git("config", "filter.slow.clean", "sleep 10; cat")
	write(t, dir, "a.go", "two\n")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := unsaved(ctx, filepath.Join(dir, "a.go"))
	if err == nil {
		t.Error("a git that did not finish was answered")
	}
	if took := time.Since(began); took > 6*time.Second {
		t.Errorf("answered after %s", took)
	}
}

// What a clean filter says is not what git says: git answered here.
func TestFilterThatSpeaksLikeGit(t *testing.T) {
	dir, git := repo(t)
	write(t, dir, ".gitattributes", "a.go filter=chatty\n")
	git("config", "filter.chatty.clean", "echo 'fatal: not a git repository: x' >&2; cat")
	write(t, dir, "a.go", "two\n")
	got, err := unsaved(context.Background(), filepath.Join(dir, "a.go"))
	if !got || err != nil {
		t.Errorf("unsaved = %v, %v; want true, nil", got, err)
	}
}

// A path that cannot be followed is said, not guessed.
func TestLinkLoop(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("loop", filepath.Join(dir, "loop")); err != nil {
		t.Skip(err)
	}
	_, err := unsaved(context.Background(), filepath.Join(dir, "loop"))
	if err == nil {
		t.Fatal("a link to itself was answered")
	}
	// The message is shown: it must blame the link, not a missing file.
	if errors.Is(err, os.ErrNotExist) {
		t.Errorf("a link to itself was called a missing file: %v", err)
	}
}

func FuzzCheck(f *testing.F) {
	f.Add(`git show main:a.go > a.go`)
	f.Add(`cd "$X" && { git show a; } | tee -a b >& c`)
	f.Add(`git show > $'a' "b${HOME}" ~/c \`)
	f.Fuzz(func(t *testing.T, cmd string) {
		if !mayInvolve(cmd) {
			return
		}
		got := check(cmd, "/r", "/h", func(p string) (bool, error) {
			if !filepath.IsAbs(p) {
				t.Errorf("%q: asked about the relative path %q", cmd, p)
			}
			return true, nil
		})
		if got.Found() && !strings.Contains(cmd, got.Match) {
			t.Errorf("%q: matched %q, which is not in it", cmd, got.Match)
		}
	})
}
