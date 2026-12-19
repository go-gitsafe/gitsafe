package refusalremoved

import "testing"

// FuzzCheck: the parser never panics and never loops, whatever it is fed. The
// directory holds no file, so nothing a -F names is readable.
func FuzzCheck(f *testing.F) {
	for _, s := range []string{
		`git commit -m 'Refusal-Removed: x'`,
		"git commit -F - <<'EOF'\nRefusal-Removed: x\nEOF",
		`bash -c "cd /x; git -C y commit --trailer 'refusal-removed=1'"`,
		`env A=1 timeout 3 git commit -am'fix'`,
		`git commit-tree HEAD^{tree} -p HEAD -m x`,
		`eval "$(git commit -m 'a')"`,
		`git commit --mess= --fil= --tr=`,
		`git commit -F ` + "`",
		`bash -c 'bash -c "bash -c \"git commit -m x\""'`,
	} {
		f.Add(s)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, cmd string) {
		_ = Check(cmd, dir, "/home/u")
	})
}
