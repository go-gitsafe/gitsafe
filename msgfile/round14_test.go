package msgfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A nested text is grown by the walk (a directory of up to MaxPath bytes is
// substituted for each $PWD), so the size cap must hold per text, not for the
// outer command only.
func TestGrownNestedTextIsRefusedBySize(t *testing.T) {
	dir := "/" + strings.Repeat("d", 3500)
	for name, cmd := range map[string]string{
		"eval":     `eval "$PWD$PWD$PWD"`,
		"sh -c":    `sh -c "$PWD$PWD$PWD"`,
		"bash -c":  `bash -c "$PWD$PWD$PWD"`,
		"trap":     `trap "$PWD$PWD$PWD" EXIT`,
		"heredoc":  "sh <<EOF\n$PWD$PWD$PWD\nEOF",
		"herestr":  `sh <<< "$PWD$PWD$PWD"`,
		"env -S":   `env -S "$PWD$PWD$PWD"`,
		"nested":   `eval 'eval "$PWD$PWD$PWD"'`,
		"cd+eval":  `cd ` + dir + `; eval "$PWD$PWD$PWD"`,
		"operator": `eval "$PWD&&$PWD&&$PWD"`,
	} {
		if len(cmd) > MaxCommand {
			t.Fatalf("%s: outer command must be admitted by size (%d bytes)", name, len(cmd))
		}
		if f := Check(cmd, dir, "/home/u"); !f.Found() {
			t.Errorf("%s: a nested text over %d bytes was read", name, MaxCommand)
		}
	}
}

// Every parse goes through check: the only call to the parser in the package's
// non-test sources is in parse.go, once.
func TestEveryParseGoesThroughTheChokePoint(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(string(b), "syntax.NewParser(")
		if n > 0 && f != "parse.go" {
			t.Errorf("%s parses without going through check", f)
		}
		calls += n
	}
	if calls != 1 {
		t.Errorf("want exactly 1 parser construction (in check), found %d", calls)
	}
}
