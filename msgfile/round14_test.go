package msgfile

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// modImporter resolves the shell parser's package from source (so its objects are
// the real ones) and gives every other import an empty package: the type checker
// goes on past the errors that follow, and it still records what each identifier
// of the shell parser's package resolves to.
type modImporter struct {
	real types.Importer
	fake map[string]*types.Package
}

func (m *modImporter) Import(path string) (*types.Package, error) {
	if path == shSyntax {
		return m.real.Import(path)
	}
	if p, ok := m.fake[path]; ok {
		return p, nil
	}
	p := types.NewPackage(path, filepath.Base(path))
	p.MarkComplete()
	m.fake[path] = p
	return p, nil
}

var (
	sourceOnce sync.Once
	sourceImp  types.Importer
)

// parserUse lists what is wrong with the module under root: every identifier that
// RESOLVES (go/types, info.Uses) to the shell parser's constructor `NewParser` or
// its type `Parser`, in any non-test file of any package, under any import name
// (alias, dot), as a call, a function value, a package-level var or a wrapper
// function, is a reader. Only one is allowed: the constructor, once, in
// msgfile/parse.go (check).
func parserUse(t *testing.T, root string) []string {
	t.Helper()
	sourceOnce.Do(func() { sourceImp = importer.ForCompiler(token.NewFileSet(), "source", nil) })
	byDir := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); p != root && (strings.HasPrefix(n, ".") || n == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			byDir[filepath.Dir(p)] = append(byDir[filepath.Dir(p)], p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	constructions := 0
	for dir, paths := range byDir {
		fset := token.NewFileSet()
		byPkg := map[string][]*ast.File{}
		for _, path := range paths {
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			byPkg[f.Name.Name] = append(byPkg[f.Name.Name], f)
		}
		for name, files := range byPkg {
			info := &types.Info{Uses: map[*ast.Ident]types.Object{}}
			conf := types.Config{
				Importer:    &modImporter{real: sourceImp, fake: map[string]*types.Package{}},
				Error:       func(error) {},
				FakeImportC: true,
			}
			conf.Check(name, fset, files, info)
			for id, obj := range info.Uses {
				if obj.Pkg() == nil || obj.Pkg().Path() != shSyntax || (obj.Name() != "NewParser" && obj.Name() != "Parser") {
					continue
				}
				rel, _ := filepath.Rel(root, fset.Position(id.Pos()).Filename)
				base := filepath.ToSlash(rel)
				if base == "msgfile/parse.go" && obj.Name() == "NewParser" {
					constructions++
					continue
				}
				bad = append(bad, base+" uses the shell parser's "+obj.Name()+" ("+filepath.Base(dir)+"); only check in parse.go may construct one")
			}
		}
	}
	if constructions != 1 {
		bad = append(bad, "parse.go must construct the parser exactly once (in check), found "+strconv.Itoa(constructions))
	}
	sort.Strings(bad)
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
		"package-level var":    {"msgfile/second.go", "package msgfile\n\nimport \"" + shSyntax + "\"\n\nvar ctor = syntax.NewParser\n\nfunc g() { _ = ctor() }\n"},
		"wrapper in a package": {"other/w.go", "package other\n\nimport s \"" + shSyntax + "\"\n\nfunc New() *s.Parser { return s.NewParser() }\n"},
		"type literal":         {"other/t.go", "package other\n\nimport \"" + shSyntax + "\"\n\nvar p = &syntax.Parser{}\n"},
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
