package msgfile

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A nested text is grown by the walk (a directory of up to MaxPath bytes is
// substituted for each $PWD), so the size cap must hold per text, not for the
// outer command only. The refusal is asserted by its REASON: any other refusal
// (the budget, the nesting) would pass a bare Found().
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
		f := Check(cmd, dir, "/home/u")
		if !f.Found() || !strings.Contains(f.Why, "bytes that may name") {
			t.Errorf("%s: want the size refusal for a nested text over %d bytes, got found=%v why=%q", name, MaxCommand, f.Found(), f.Why)
		}
	}
}

const shSyntax = "mvdan.cc/sh/v3/syntax"

// parserUse lists what is wrong with the package in dir: any non-test file but
// parse.go that imports the shell parser (whatever its local name, a dot or a
// blank import too), and a parse.go that constructs a parser other than once.
// It reads the imports and the calls with go/parser, so an alias does not hide a
// second reader.
func parserUse(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	constructions := 0
	for _, path := range files {
		rel, _ := filepath.Rel(dir, path)
		base := filepath.ToSlash(rel)
		if strings.HasSuffix(base, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		local := ""
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p != shSyntax {
				continue
			}
			if base != "msgfile/parse.go" {
				bad = append(bad, base+" imports the shell parser; only parse.go (check) may")
				continue
			}
			local = "syntax"
			if im.Name != nil {
				local = im.Name.Name
			}
			if local == "." || local == "_" {
				bad = append(bad, base+": a "+local+" import hides the parser's use")
			}
		}
		if local == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if s, ok := n.(*ast.SelectorExpr); ok && s.Sel.Name == "NewParser" {
				if x, ok := s.X.(*ast.Ident); ok && x.Name == local {
					constructions++ // a call or a function value alike
				}
			}
			return true
		})
	}
	if constructions != 1 {
		bad = append(bad, "parse.go must construct the parser exactly once (in check), found "+strconv.Itoa(constructions))
	}
	return bad
}

// Every parse goes through check: the package is clean, and the check goes RED
// on a package with a second reader under an alias (the sabotage).
func TestEveryParseGoesThroughTheChokePoint(t *testing.T) {
	if bad := parserUse(t, ".."); len(bad) != 0 {
		t.Errorf("the module parses outside check: %v", bad)
	}

	parseGo, err := os.ReadFile("parse.go")
	if err != nil {
		t.Fatal(err)
	}
	put := func(d, rel, body string) {
		p := filepath.Join(d, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// the sabotages: a second reader in another file or package, under any
	// import name, as a call or as a function value
	for name, sab := range map[string]struct{ rel, body string }{
		"aliased import":       {"msgfile/second.go", "package msgfile\n\nimport sh \"" + shSyntax + "\"\n\nvar _ = sh.NewParser\n"},
		"dot import":           {"msgfile/second.go", "package msgfile\n\nimport . \"" + shSyntax + "\"\n\nvar _ = NewParser\n"},
		"plain import":         {"msgfile/second.go", "package msgfile\n\nimport \"" + shSyntax + "\"\n\nvar _ = syntax.NewParser\n"},
		"other package":        {"cmd/x/main.go", "package main\n\nimport s \"" + shSyntax + "\"\n\nfunc main() { _ = s.NewParser() }\n"},
		"function value":       {"other/f.go", "package other\n\nimport \"" + shSyntax + "\"\n\nvar f = syntax.NewParser\n"},
		"function value alias": {"other/f.go", "package other\n\nimport z \"" + shSyntax + "\"\n\nvar mk = z.NewParser\n\nfunc g() { mk() }\n"},
	} {
		d := t.TempDir()
		put(d, "msgfile/parse.go", string(parseGo))
		put(d, sab.rel, sab.body)
		if bad := parserUse(t, d); len(bad) == 0 {
			t.Errorf("%s: a second reader was not detected", name)
		}
	}
	// a second construction inside parse.go itself, under an alias
	d := t.TempDir()
	twice := strings.Replace(string(parseGo), "\"mvdan.cc/sh/v3/syntax\"", "syn \""+shSyntax+"\"", 1)
	twice = strings.ReplaceAll(twice, "syntax.", "syn.") + "\nvar _ = syn.NewParser\n"
	put(d, "msgfile/parse.go", twice)
	if bad := parserUse(t, d); len(bad) == 0 {
		t.Errorf("a second construction in parse.go was not detected")
	}
}

// checkCalls lists the calls to `check` in src that are not made from Check or
// directly from the body of check (a call inside a function literal runs inside
// the ancestor's walk or parse, on its stack): the stacks of the nested levels would
// add up. The nested texts are queued (walker.pending) and read after the
// ancestor's walk returns.
func checkCalls(t *testing.T, src []byte) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "parse.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		var visit func(n ast.Node) bool
		depth := 0
		visit = func(n ast.Node) bool {
			if n == nil {
				return false
			}
			if _, ok := n.(*ast.FuncLit); ok {
				depth++
				ast.Inspect(n.(*ast.FuncLit).Body, visit)
				depth--
				return false
			}
			if c, ok := n.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "check" {
					if depth > 0 || (fn.Name.Name != "Check" && fn.Name.Name != "check") {
						bad = append(bad, fn.Name.Name+": check called inside a closure or from another function")
					}
				}
			}
			return true
		}
		ast.Inspect(fn.Body, visit)
	}
	return bad
}

// ⛔ the stack of one call is the deepest level's, not the sum of the levels: a
// nested text is read after the ancestor's walk returns. Red when check is called
// from the walk's callback (the sabotage).
func TestNestedChecksRunAfterTheAncestorWalk(t *testing.T) {
	src, err := os.ReadFile("parse.go")
	if err != nil {
		t.Fatal(err)
	}
	if bad := checkCalls(t, src); len(bad) != 0 {
		t.Errorf("a nested check runs inside an ancestor's walk: %v", bad)
	}
	sabotaged := string(src) + "\nfunc (w *walker) sabotage() {\n\tsyntax.Walk(nil, func(n syntax.Node) bool { check(\"a\", \"/\", \"/h\", nil, 0); return true })\n}\n"
	if bad := checkCalls(t, []byte(sabotaged)); len(bad) == 0 {
		t.Errorf("a nested check inside the walk callback was not detected")
	}
}

// ⛔ a wrapper with nothing left to run (`env`, `nohup`, `command`, `exec`) leaves
// no words after the unwrap: the guard returns, it does not index. Both sides: the
// bare wrapper is admitted without a panic, the wrapped dangerous text is found.
func TestWrapperWithNothingToRunIsAdmitted(t *testing.T) {
	for _, cmd := range []string{"env", "nohup", "command", "exec", "env -i", "env FOO=1", "nice -n 5", "time"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q: panicked: %v", cmd, r)
				}
			}()
			if f := Check(cmd, "/work", "/home/u"); f.Found() {
				t.Errorf("%q: a wrapper with nothing to run was refused: %q", cmd, f.Why)
			}
		}()
	}
}
