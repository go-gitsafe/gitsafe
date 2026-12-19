package refusalremoved

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const home = "/home/u"

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInlineMessages(t *testing.T) {
	dir := t.TempDir()
	refuse := map[string]string{
		"-m":                        `git commit -m 'fix' -m 'Refusal-Removed: ok'`,
		"-m multi-line":             "git commit -m 'fix\n\nRefusal-Removed: ok'",
		"-m lower case":             `git commit -m 'x' -m 'refusal-removed: ok'`,
		"-m upper case":             `git commit -m 'REFUSAL-REMOVED: ok'`,
		"-m spaces":                 `git commit -m '  Refusal-Removed :  ok'`,
		"-m not the last paragraph": "git commit -m 'Refusal-Removed: ok\n\nmore prose'",
		"-m attached":               `git commit -m'Refusal-Removed: ok'`,
		"-am cluster":               `git commit -am 'Refusal-Removed: ok'`,
		"-sm cluster attached":      `git commit -sm'Refusal-Removed: ok'`,
		"--message":                 `git commit --message 'Refusal-Removed: ok'`,
		"--message=":                `git commit --message='Refusal-Removed: ok'`,
		"--mess prefix":             `git commit --mess='Refusal-Removed: ok'`,
		"--me prefix":               `git commit --me 'Refusal-Removed: ok'`,
		"literal backslash-n":       `git commit -m $'fix\nRefusal-Removed: ok'`,
		"crlf":                      "git commit -m $'x\r\nRefusal-Removed: ok'",
		"--trailer colon":           `git commit -m x --trailer 'Refusal-Removed: ok'`,
		"--trailer equals":          `git commit -m x --trailer 'Refusal-Removed=ok'`,
		"--trailer attached":        `git commit -m x --trailer='Refusal-Removed: ok'`,
		"--trailer bare key":        `git commit -m x --trailer Refusal-Removed`,
		"--trailer case":            `git commit -m x --trailer 'REFUSAL-removed: ok'`,
		"--trailer prefix":          `git commit -m x --trail 'Refusal-Removed: ok'`,
		"--trailer without -m":      `git commit --trailer 'Refusal-Removed: ok'`,
		"amend with -m":             `git commit --amend -m 'Refusal-Removed: ok'`,
		"amend with trailer":        `git commit --amend --no-edit --trailer 'Refusal-Removed: ok'`,
		"after cd":                  `cd /x && git commit -m 'Refusal-Removed: ok'`,
		"git -C":                    `git -C /x commit -m 'Refusal-Removed: ok'`,
		"git -c":                    `git -c user.name=x commit -m 'Refusal-Removed: ok'`,
		"git --no-pager":            `git --no-pager commit -m 'Refusal-Removed: ok'`,
		"absolute git":              `/usr/bin/git commit -m 'Refusal-Removed: ok'`,
		"env prefix":                `FOO=1 git commit -m 'Refusal-Removed: ok'`,
		"env wrapper":               `env FOO=1 git commit -m 'Refusal-Removed: ok'`,
		"env -u wrapper":            `env -u FOO git commit -m 'Refusal-Removed: ok'`,
		"sudo wrapper":              `sudo -u me git commit -m 'Refusal-Removed: ok'`,
		"command wrapper":           `command git commit -m 'Refusal-Removed: ok'`,
		"timeout wrapper":           `timeout 30 git commit -m 'Refusal-Removed: ok'`,
		"timeout option":            `timeout -s KILL 30 git commit -m 'Refusal-Removed: ok'`,
		"nohup wrapper":             `nohup git commit -m 'Refusal-Removed: ok'`,
		"two wrappers":              `time nice -n 5 git commit -m 'Refusal-Removed: ok'`,
		"bash -c":                   `bash -c "git commit -m 'Refusal-Removed: ok'"`,
		"sh -lc":                    `sh -lc "git commit -m 'Refusal-Removed: ok'"`,
		"zsh -c with cd":            `zsh -c "cd /x; git commit -m 'Refusal-Removed: ok'"`,
		"bash -c nested":            `bash -c "bash -c \"git commit -m 'Refusal-Removed: ok'\""`,
		"eval":                      `eval git commit -m 'Refusal-Removed: ok'`,
		"subshell":                  `(git commit -m 'Refusal-Removed: ok')`,
		"after &&":                  `git add -A && git commit -m 'Refusal-Removed: ok' && true`,
		"after ;":                   `true; git commit -m 'Refusal-Removed: ok'`,
		"substitution":              `echo "$(git commit -m 'Refusal-Removed: ok')"`,
		"heredoc in -m":             "git commit -m \"$(cat <<'EOF'\nfix\n\nRefusal-Removed: ok\nEOF\n)\"",
		"commit-tree -m":            `git commit-tree HEAD^{tree} -p HEAD -m 'Refusal-Removed: ok'`,
		"commit-tree no message":    "git commit-tree HEAD^{tree} <<'EOF'\nRefusal-Removed: ok\nEOF",
		"commit-tree -F -":          "git commit-tree HEAD^{tree} -F - <<EOF\nx\nRefusal-Removed: ok\nEOF",
		"-F - heredoc":              "git commit -F - <<'EOF'\nfix\n\nRefusal-Removed: ok\nEOF",
		"-F /dev/stdin heredoc":     "git commit -F /dev/stdin <<'EOF'\nRefusal-Removed: ok\nEOF",
		"file written by heredoc":   "cat > msg.txt <<'EOF'\nfix\n\nRefusal-Removed: ok\nEOF\ngit commit -F msg.txt",
		"file written by printf":    `printf 'x\nRefusal-Removed: ok\n' > msg.txt && git commit -F msg.txt`,
	}
	for name, cmd := range refuse {
		if f := Check(cmd, dir, home); !f.Found() {
			t.Errorf("%s: allowed %q", name, cmd)
		}
	}
	allow := map[string]string{
		"no trailer":             `git commit -m 'fix the parser'`,
		"prose mentions it":      `git commit -m 'refuse a Refusal-Removed trailer written by an agent'`,
		"prose, colon later":     `git commit -m 'the Refusal-Removed: trailer is refused'`,
		"key as prefix":          `git commit -m 'Refusal-Removed-By: me'`,
		"key as suffix":          `git commit -m 'No-Refusal-Removed: me'`,
		"no colon":               `git commit -m 'Refusal-Removed'`,
		"other trailer":          `git commit -m 'x' --trailer 'Co-Authored-By: me'`,
		"trailer value names it": `git commit -m 'x' --trailer 'Note: Refusal-Removed: a'`,
		"grep":                   `grep -rn 'Refusal-Removed:' .`,
		"git log grep":           `git log --grep='Refusal-Removed:'`,
		"echo":                   `echo 'Refusal-Removed: ok'`,
		"git commit editor":      `git commit`,
		"amend no edit":          `git commit --amend --no-edit`,
		"reuse message":          `git commit -C HEAD`,
		"not commit":             `git log -m 'Refusal-Removed: ok'`,
		"another program":        `mycommit -m 'Refusal-Removed: ok'`,
		"after --":               `git commit -m x -- 'Refusal-Removed: ok'`,
		"fixup is not file":      `git commit --fixup=abc123`,
		"-c config value":        `git -c 'x=Refusal-Removed: ok' commit -m x`,
		"bash -c no commit":      `bash -c "echo 'Refusal-Removed: ok'"`,
		"bash script file":       `bash script.sh`,
		"-F missing file":        `git commit -F nothere.txt`,
		"-F - without evidence":  `git commit -F -`,
		"-F a file naming it":    "git commit -F msg.txt",
		"quoted heredoc else":    "cat <<'EOF'\nRefusal-Removed: ok\nEOF\ngit commit -m x",
		"shell without -c":       `bash -x script.sh && git commit -m x`,
		"cd then clean":          `cd /x && git commit -m 'fix'`,
		"-S attached key":        `git commit -SABC -m 'fix'`,
		"-u attached":            `git commit -uno -m 'fix'`,
		"commit-tree clean":      `git commit-tree HEAD^{tree} -p HEAD -m 'fix'`,
		"commit-tree -p value":   `git commit-tree -p Refusal-Removed:x HEAD^{tree} -m fix`,
	}
	for name, cmd := range allow {
		if f := Check(cmd, dir, home); f.Found() {
			t.Errorf("%s: refused %q (%s)", name, cmd, f.Why())
		}
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	h := t.TempDir()
	write(t, dir, "bad.txt", "fix\n\nRefusal-Removed: ok\n")
	write(t, dir, "good.txt", "fix\n\nSigned-off-by: me\n")
	write(t, sub, "bad.txt", "Refusal-Removed: in sub\n")
	write(t, h, "bad.txt", "refusal-removed : in home\n")
	write(t, dir, "mixed.txt", "Refusal-Removed: first\n\nprose\n\nlast paragraph\n")

	refuse := map[string]string{
		"-F relative":      `git commit -F bad.txt`,
		"-F attached":      `git commit -Fbad.txt`,
		"--file":           `git commit --file bad.txt`,
		"--file=":          `git commit --file=bad.txt`,
		"--fil prefix":     `git commit --fil=bad.txt`,
		"-F absolute":      `git commit -F ` + dir + `/bad.txt`,
		"cd relative":      `cd sub && git commit -F bad.txt`,
		"cd absolute":      `cd ` + sub + ` && git commit -F bad.txt`,
		"cd then cd back":  `cd sub && cd .. && git commit -F bad.txt`,
		"git -C":           `git -C sub commit -F bad.txt`,
		"git -C absolute":  `git -C ` + sub + ` commit -F bad.txt`,
		"git -C then cd":   `cd /nowhere && git -C ` + dir + ` commit -F bad.txt`,
		"~ file":           `git commit -F ~/bad.txt`,
		"$HOME file":       `git commit -F $HOME/bad.txt`,
		"cd ~":             `cd ~ && git commit -F bad.txt`,
		"cd bare":          `cd && git commit -F bad.txt`,
		"pushd":            `pushd sub && git commit -F bad.txt`,
		"cd with flag":     `cd -P sub && git commit -F bad.txt`,
		"cd with --":       `cd -- sub && git commit -F bad.txt`,
		"amend with -F":    `git commit --amend -F bad.txt`,
		"trailer in first": `git commit -F mixed.txt`,
		"behind env":       `env A=1 git commit -F bad.txt`,
		"bash -c":          `bash -c 'git commit -F bad.txt'`,
		"commit-tree -F":   `git commit-tree HEAD^{tree} -F bad.txt`,
		"cd in bash -c":    `bash -c 'cd sub; git commit -F bad.txt'`,
		"cd in eval":       `eval 'cd sub; git commit -F bad.txt'`,
	}
	for name, cmd := range refuse {
		cwd := dir
		if strings.Contains(name, "~") || strings.Contains(name, "HOME") || name == "cd bare" || name == "cd ~" {
			cwd = dir
		}
		if f := Check(cmd, cwd, h); !f.Found() {
			t.Errorf("%s: allowed %q", name, cmd)
		}
	}
	allow := map[string]string{
		"clean file":           `git commit -F good.txt`,
		"other directory":      `cd sub && git commit -F good.txt`,
		"cd moves away":        `cd sub && git commit -F good.txt --amend`,
		"-C moves away":        `git -C sub commit -F good.txt`,
		"missing file":         `git commit -F missing.txt`,
		"a directory":          `git commit -F sub`,
		"-m clean, -F clean":   `git commit -m x -F good.txt`,
		"wrong cwd":            `git commit -F ../bad.txt`,
		"home clean":           `git commit -F ~/good.txt`,
		"cd away from the bad": `cd sub && git commit -F ../good.txt`,
	}
	for name, cmd := range allow {
		if f := Check(cmd, dir, h); f.Found() {
			t.Errorf("%s: refused %q (%s)", name, cmd, f.Why())
		}
	}
	// A relative path is resolved against the cwd the command runs in.
	if f := Check(`git commit -F bad.txt`, sub, h); !f.Found() {
		t.Error("the file in the cwd was not read")
	}
	if f := Check(`git commit -F good.txt`, sub, h); f.Found() {
		t.Error("a relative path was read from the wrong directory")
	}
	if f := Check(`git commit -F bad.txt`, "", h); f.Found() {
		t.Error("an empty cwd must read ./bad.txt of the process, which is absent")
	}
}

func TestBoundedAndOddFiles(t *testing.T) {
	dir := t.TempDir()
	// A trailer in the last window of a big file is seen; one before it is not read.
	filler := strings.Repeat("a long line of prose, no trailer here\n", 20000)
	if len(filler) < 2*maxRead {
		t.Fatal("filler too small")
	}
	write(t, dir, "tail.txt", filler+"Refusal-Removed: ok\n")
	write(t, dir, "head.txt", "Refusal-Removed: ok\n"+filler)
	if f := Check(`git commit -F tail.txt`, dir, home); !f.Found() {
		t.Error("a trailer in the last window of a big file was missed")
	}
	if f := Check(`git commit -F head.txt`, dir, home); f.Found() {
		t.Error("the head of an oversized file was read")
	}
	// An exactly-maxRead file is read whole.
	body := "Refusal-Removed: ok\n" + strings.Repeat("x", maxRead-len("Refusal-Removed: ok\n"))
	write(t, dir, "exact.txt", body)
	if f := Check(`git commit -F exact.txt`, dir, home); !f.Found() {
		t.Error("a file of exactly the window was cut")
	}
	// One byte over: the first byte is outside the window.
	write(t, dir, "over.txt", "Refusal-Removed: ok\n"+strings.Repeat("x", maxRead))
	if f := Check(`git commit -F over.txt`, dir, home); f.Found() {
		t.Error("the window starts too early")
	}
	// A FIFO is never opened for reading (it would block): it is a stream.
	if f := Check(`git commit -F /dev/null`, dir, home); f.Found() {
		t.Error("a device was judged a message")
	}
	if text, ok := readMessage(dir, home, "/dev/null"); ok || text != "" {
		t.Error("a device was read")
	}
	for _, p := range []string{"", "-", "/dev/stdin", "/dev/fd/0", dir} {
		if _, ok := readMessage(dir, home, p); ok {
			t.Errorf("readMessage(%q) answered", p)
		}
	}
}

// Its own test: were the guard gone, the missing file would panic and hide the
// assertions of the other cases.
func TestMissingFileIsNotRead(t *testing.T) {
	dir := t.TempDir()
	if text, ok := readMessage(dir, home, "sub-missing"); ok || text != "" {
		t.Errorf("a missing file answered %q", text)
	}
}

// A statement that is only wrappers or assignments has no command left: it
// allows, and the scan goes on to the next statement, which is judged.
func TestStatementWithNoCommandLeft(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []string{"FOO=1", "env", "sudo -u root", "timeout"} {
		if f := Check(c, dir, home); f.Found() {
			t.Errorf("%q refused: %s", c, f)
		}
		if f := Check(c+"; git commit -m 'Refusal-Removed: x'", dir, home); !f.Found() {
			t.Errorf("%q hid the commit after it", c)
		}
	}
}

func TestDepthIsBounded(t *testing.T) {
	cmd := `git commit -m 'Refusal-Removed: ok'`
	for i := 0; i < maxDepth; i++ {
		if !Check(cmd, "/", home).Found() {
			t.Fatalf("depth %d: not found", i)
		}
		cmd = "bash -c " + shellQuote(cmd)
	}
	if !Check(cmd, "/", home).Found() {
		t.Error("a nesting at the bound was not followed")
	}
	// One more level is past the bound: every doubt allows.
	cmd = "bash -c " + shellQuote(cmd)
	if Check(cmd, "/", home).Found() {
		t.Error("nesting past the bound was followed")
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func TestFindingText(t *testing.T) {
	f := Check(`git commit -m 'x' -m 'Refusal-Removed: because'`, "/", home)
	if !f.Found() || f.Via != "git commit -m" || f.Line != "Refusal-Removed: because" {
		t.Fatalf("finding = %+v", f)
	}
	if !strings.Contains(f.Why(), "Refusal-Removed") || !strings.Contains(f.Why(), "git commit -m") {
		t.Errorf("why = %q", f.Why())
	}
	if f.String() != "line: Refusal-Removed: because" {
		t.Errorf("string = %q", f.String())
	}
	for _, want := range []string{"NO escape", "go-fleettools/mutate", "mutate#90", "keep the original refusal", "add the new refusal"} {
		if !strings.Contains(Advice, want) {
			t.Errorf("advice lacks %q", want)
		}
	}
	if (Finding{}).Found() {
		t.Error("the zero value found something")
	}
	long := Check(`git commit -m 'Refusal-Removed: `+strings.Repeat("y", 300)+`'`, "/", home)
	if len([]rune(long.Line)) > 125 {
		t.Errorf("line not clipped: %d", len(long.Line))
	}
	via := Check(`git commit --trailer 'Refusal-Removed: z'`, "/", home)
	if via.Via != "git commit --trailer" {
		t.Errorf("via = %q", via.Via)
	}
	tree := Check("git commit-tree T <<'EOF'\nRefusal-Removed: z\nEOF", "/", home)
	if !strings.HasPrefix(tree.Via, "git commit-tree") {
		t.Errorf("via = %q", tree.Via)
	}
}

func TestHelpers(t *testing.T) {
	if !prefixOf("message", "me", 2) || prefixOf("message", "m", 2) || prefixOf("message", "mx", 2) || !prefixOf("message", "message", 2) || prefixOf("message", "messages", 2) {
		t.Error("prefixOf")
	}
	for _, w := range []string{"A=1", "_a=", "a1=b", "A_B=c"} {
		if !isAssign(w) {
			t.Errorf("isAssign(%q) = false", w)
		}
	}
	for _, w := range []string{"=1", "1a=b", "-a=b", "a-b=c", "plain", ""} {
		if isAssign(w) {
			t.Errorf("isAssign(%q) = true", w)
		}
	}
	if base("/a/b/git") != "git" || base("git") != "git" {
		t.Error("base")
	}
	if resolve("/d", "/h", "x") != "/d/x" || resolve("/d/", "/h", "x") != "/d/x" || resolve("/d", "/h", "/a") != "/a" ||
		resolve("/d", "/h", "~") != "/h" || resolve("/d", "/h", "$HOME") != "/h" ||
		resolve("/d", "/h", "~/x") != "/h/x" || resolve("/d", "/h", "$HOME/x") != "/h/x" {
		t.Error("resolve")
	}
	if chdir("/d", "/h", nil) != "/h" || chdir("/d", "/h", []string{"-"}) != "/d" || chdir("/d", "/h", []string{"-L", "--", "x"}) != "/d/x" {
		t.Error("chdir")
	}
	if s, ok := dashC([]string{"-c", "echo"}); !ok || s != "echo" {
		t.Error("dashC -c")
	}
	if s, ok := dashC([]string{"-l", "-c", "echo"}); !ok || s != "echo" {
		t.Error("dashC -l -c")
	}
	if s, ok := dashC([]string{"-lc", "echo"}); !ok || s != "echo" {
		t.Error("dashC -lc")
	}
	if s, ok := dashC([]string{"-c", "--", "echo"}); !ok || s != "echo" {
		t.Error("dashC --")
	}
	if _, ok := dashC([]string{"script.sh"}); ok {
		t.Error("dashC script")
	}
	if _, ok := dashC([]string{"-x", "script.sh"}); ok {
		t.Error("dashC -x script")
	}
	if _, ok := dashC([]string{"--rcfile", "x", "-c", "y"}); ok {
		t.Error("dashC long option value")
	}
	if _, ok := dashC(nil); ok {
		t.Error("dashC nil")
	}
	for _, n := range []string{"bash", "sh", "zsh", "dash", "ksh", "ash"} {
		if !isShell(n) {
			t.Errorf("isShell(%q)", n)
		}
	}
	if isShell("fish") || isShell("") {
		t.Error("isShell")
	}
	if len(unwrap(nil)) != 0 || len(unwrap([]string{"A=1"})) != 0 {
		t.Error("unwrap empty")
	}
	if got := unwrap([]string{"env", "-u", "B", "A=1", "git", "x"}); len(got) != 2 || got[0] != "git" {
		t.Errorf("unwrap env = %v", got)
	}
	if got := unwrap([]string{"timeout", "-k", "5", "30", "git"}); len(got) != 1 || got[0] != "git" {
		t.Errorf("unwrap timeout = %v", got)
	}
	if got := unwrap([]string{"sudo", "-", "git"}); len(got) == 0 || got[0] != "-" {
		t.Errorf("unwrap lone dash = %v", got)
	}
	if got := unwrap([]string{"command"}); len(got) != 0 {
		t.Errorf("unwrap bare wrapper = %v", got)
	}
	if got := unwrap([]string{"sudo", "-u"}); len(got) != 0 {
		t.Errorf("unwrap valued option at the end = %v", got)
	}
	if got := unwrap([]string{"timeout"}); len(got) != 0 {
		t.Errorf("unwrap bare timeout = %v", got)
	}
	if at, sub, rest := subcommand([]string{"-C", "x", "commit", "-m"}, "/d", "/h"); at != "/d/x" || sub != "commit" || len(rest) != 1 {
		t.Error("subcommand -C")
	}
	if at, sub, _ := subcommand([]string{"-C"}, "/d", "/h"); at != "/d" || sub != "" {
		t.Error("subcommand dangling -C")
	}
	if _, sub, _ := subcommand([]string{"--git-dir", "x", "--work-tree", "y", "--namespace", "z", "-c", "a=b", "log"}, "/d", "/h"); sub != "log" {
		t.Error("subcommand valued options")
	}
	if _, sub, _ := subcommand(nil, "/d", "/h"); sub != "" {
		t.Error("subcommand nil")
	}
}

func TestOptionParsing(t *testing.T) {
	cases := []struct {
		sub, a string
		rest   []string
		kind   optKind
		val    string
		used   int
	}{
		{"commit", "-m", []string{"v", "x"}, optMessage, "v", 1},
		{"commit", "-mv", []string{"x"}, optMessage, "v", 0},
		{"commit", "-m", nil, optMessage, "", 0},
		{"commit", "-amv", nil, optMessage, "v", 0},
		{"commit", "-am", []string{"v"}, optMessage, "v", 1},
		{"commit", "-F", []string{"f"}, optFile, "f", 1},
		{"commit", "-Ff", nil, optFile, "f", 0},
		{"commit", "-C", []string{"HEAD", "-m"}, optNone, "", 1},
		{"commit", "-c", []string{"HEAD"}, optNone, "", 1},
		{"commit", "-t", []string{"f"}, optNone, "", 1},
		{"commit", "-SKEY", []string{"-m"}, optNone, "", 0},
		{"commit", "-uno", []string{"-m"}, optNone, "", 0},
		{"commit", "-p", []string{"x"}, optNone, "", 0},
		{"commit-tree", "-p", []string{"HEAD", "-m"}, optNone, "", 1},
		{"commit-tree", "-m", []string{"v"}, optMessage, "v", 1},
		{"commit", "--message", []string{"v"}, optMessage, "v", 1},
		{"commit", "--message=v", nil, optMessage, "v", 0},
		{"commit", "--message", nil, optMessage, "", 0},
		{"commit", "--file", []string{"f"}, optFile, "f", 1},
		{"commit", "--fil=f", nil, optFile, "f", 0},
		{"commit", "--fi=f", nil, optNone, "", 0},
		{"commit", "--fixup=f", nil, optNone, "", 0},
		{"commit", "--trailer", []string{"t"}, optTrailer, "t", 1},
		{"commit", "--tr=t", nil, optTrailer, "t", 0},
		{"commit", "--t=t", nil, optNone, "", 0},
		{"commit", "--amend", nil, optNone, "", 0},
		{"commit", "--", nil, optNone, "", 0},
		{"commit", "-", nil, optNone, "", 0},
		{"commit", "x", nil, optNone, "", 0},
		{"commit", "", nil, optNone, "", 0},
	}
	for _, c := range cases {
		k, v, u := option(c.sub, c.a, c.rest)
		if k != c.kind || v != c.val || u != c.used {
			t.Errorf("option(%s, %q, %v) = %v %q %d, want %v %q %d", c.sub, c.a, c.rest, k, v, u, c.kind, c.val, c.used)
		}
	}
}

func TestOnlyCommitsAreRead(t *testing.T) {
	// The quick exit must not hide a commit.
	if Check(`git log -m 'Refusal-Removed: x'`, "/", home).Found() {
		t.Error("git log judged")
	}
	if !Check(`git commit -m 'Refusal-Removed: x'`, "", home).Found() {
		t.Error("empty cwd not defaulted")
	}
}

func TestUnwrapAssignmentsAfterSudo(t *testing.T) {
	if got := unwrap([]string{"sudo", "A=1", "git"}); len(got) != 1 || got[0] != "git" {
		t.Errorf("unwrap = %v", got)
	}
}

// The survivors of the first mutsweep, each held by a behaviour of its own.
func TestSweepSurvivors(t *testing.T) {
	// A command that is not a commit costs nothing: no allocation at all.
	if n := testing.AllocsPerRun(50, func() { Check("git status --short", "/", home) }); n != 0 {
		t.Errorf("a non-commit allocates %v times", n)
	}
	// --trailer: the value may itself carry a line break and a second line.
	for _, cmd := range []string{
		`git commit -m x --trailer 'a\nRefusal-Removed: y'`,
		"git commit -m x --trailer 'a\nRefusal-Removed: y'",
	} {
		if !Check(cmd, "/", home).Found() {
			t.Errorf("not refused: %q", cmd)
		}
	}
	// A positional word is not a cluster of flags: a pathspec ending in 'c' or
	// 't' would otherwise swallow the next word as its value.
	for _, cmd := range []string{
		`git commit doc -m 'Refusal-Removed: x'`,
		`git commit a.t -m 'Refusal-Removed: x'`,
	} {
		if !Check(cmd, "/", home).Found() {
			t.Errorf("a pathspec swallowed the -m: %q", cmd)
		}
	}
	// -S and -u take an attached value only: the next option stays an option.
	for _, cmd := range []string{
		`git commit -Sm -m 'Refusal-Removed: x'`,
		`git commit -um -m 'Refusal-Removed: x'`,
	} {
		if !Check(cmd, "/", home).Found() {
			t.Errorf("an attached-value flag swallowed the -m: %q", cmd)
		}
	}
	// `-F -` is stdin, never a file that happens to be named "-".
	dir := t.TempDir()
	write(t, dir, "-", "Refusal-Removed: x\n")
	if f := Check(`git commit -F -`, dir, home); f.Found() {
		t.Errorf("stdin read as the file named -: %s", f.Why())
	}
}
