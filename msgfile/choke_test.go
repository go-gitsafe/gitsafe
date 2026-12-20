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

const (
	shSyntax  = "mvdan.cc/sh/v3/syntax"
	shModule  = "mvdan.cc/sh"
	parseFile = "msgfile/parse.go"
)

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

// isParserType is the shell parser's type, or a pointer to it.
func isParserType(t types.Type) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == shSyntax && n.Obj().Name() == "Parser"
}

// mentionsParser reports whether the shell parser's type is part of t (a type
// argument that a generic helper was instantiated with, however it was inferred).
func mentionsParser(t types.Type, depth int) bool {
	if t == nil || depth > 6 {
		return false
	}
	if isParserType(t) {
		return true
	}
	switch x := t.(type) {
	case *types.Pointer:
		return mentionsParser(x.Elem(), depth+1)
	case *types.Slice:
		return mentionsParser(x.Elem(), depth+1)
	case *types.Array:
		return mentionsParser(x.Elem(), depth+1)
	case *types.Chan:
		return mentionsParser(x.Elem(), depth+1)
	case *types.Map:
		return mentionsParser(x.Key(), depth+1) || mentionsParser(x.Elem(), depth+1)
	case *types.Named:
		for i := 0; i < x.TypeArgs().Len(); i++ {
			if mentionsParser(x.TypeArgs().At(i), depth+1) {
				return true
			}
		}
		return mentionsParser(x.Underlying(), depth+1)
	case *types.Signature:
		for _, tup := range []*types.Tuple{x.Params(), x.Results()} {
			for i := 0; i < tup.Len(); i++ {
				if mentionsParser(tup.At(i).Type(), depth+1) {
					return true
				}
			}
		}
	}
	return false
}

// parserCapability names what obj lets code do with the shell parser: its
// constructor, its type, or a method of it (Parse, Words, Stmts, ...). "" is
// anything else.
func parserCapability(obj types.Object) string {
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != shSyntax {
		return ""
	}
	switch o := obj.(type) {
	case *types.Func:
		if sig, ok := o.Type().(*types.Signature); ok && sig.Recv() != nil && isParserType(sig.Recv().Type()) {
			return o.Name()
		}
		if o.Name() == "NewParser" {
			return "NewParser"
		}
	case *types.TypeName:
		if o.Name() == "Parser" {
			return "Parser"
		}
	}
	return ""
}

// directCall reports whether the identifier at the top of stack is the function
// of a call: `f(x)`, or `pkg.F(x)` / `v.M(x)` for the selector it ends. Any other
// use is a value (an assignment, an argument, a composite literal, a method
// value) that a later statement could call from anywhere.
func directCall(stack []ast.Node) bool {
	n := len(stack)
	if n < 2 {
		return false
	}
	id := stack[n-1]
	if call, ok := stack[n-2].(*ast.CallExpr); ok {
		return call.Fun == id
	}
	if sel, ok := stack[n-2].(*ast.SelectorExpr); ok && sel.Sel == id && n >= 3 {
		call, ok := stack[n-3].(*ast.CallExpr)
		return ok && call.Fun == sel
	}
	return false
}

// chokeProblems is the REACHABILITY gate of the module under root, over the
// go/types facts of every non-test file (not a spelling of one file):
//
//   - the shell parser is reachable from nothing but `check`: every use of its
//     constructor, its type or a method of it (under any import name, as a call, a
//     value, a method value or expression, a package-level var, a helper in any file
//     or package, a type argument) is refused outside the body of `check`, and inside
//     it the constructor and `Parse` are used exactly once each;
//   - `check` is referenced from nothing but `Check` and `check` itself, and never
//     from a closure (a callback of the walk would run the nested read on the stack of
//     the ancestor's): every other function, var, method or file that names `check` or
//     `Check` of the package is refused, so every path from an entry to the parser
//     passes through `check`'s own loop, after the ancestor's walk returned;
//   - no other package of the shell module (`shell`, `interp`, `expand`, ... each
//     parses or runs text) is imported anywhere, `syntax` only by parse.go; and the
//     package imports neither `reflect`, `unsafe` nor `plugin` and holds no
//     //go:linkname, the ways to reach a function without naming it.
//
// What it does not cover: code that reaches the parser without Go source naming it
// (assembly, a replaced dependency, a different module); those need a review.
func chokeProblems(t *testing.T, root string) []string {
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
	counts := map[string]int{}
	for dir, paths := range byDir {
		fset := token.NewFileSet()
		byPkg := map[string][]*ast.File{}
		for _, path := range paths {
			f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			byPkg[f.Name.Name] = append(byPkg[f.Name.Name], f)
		}
		for name, files := range byPkg {
			info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Instances: map[*ast.Ident]types.Instance{}}
			conf := types.Config{
				Importer:    &modImporter{real: sourceImp, fake: map[string]*types.Package{}},
				Error:       func(error) {},
				FakeImportC: true,
			}
			pkg, _ := conf.Check(name, fset, files, info)
			var checkObj, exported types.Object
			inMsgfile := filepath.Base(dir) == "msgfile" && pkg != nil
			if inMsgfile {
				checkObj, exported = pkg.Scope().Lookup("check"), pkg.Scope().Lookup("Check")
			}
			for _, f := range files {
				rel, _ := filepath.Rel(root, fset.Position(f.Pos()).Filename)
				rel = filepath.ToSlash(rel)
				at := func(n ast.Node) string { return rel + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) }
				for _, spec := range f.Imports {
					p, _ := strconv.Unquote(spec.Path.Value)
					switch {
					case strings.HasPrefix(p, shModule) && !(rel == parseFile && p == shSyntax):
						bad = append(bad, at(spec)+" imports "+p+": only "+parseFile+" imports "+shSyntax+", no other package of the shell module is imported")
					case inMsgfile && (p == "reflect" || p == "unsafe" || p == "plugin"):
						bad = append(bad, at(spec)+" imports "+p+": a function can be reached through it without being named")
					}
				}
				for _, cg := range f.Comments {
					for _, c := range cg.List {
						if strings.HasPrefix(c.Text, "//go:linkname") {
							bad = append(bad, at(c)+" holds a go:linkname: it reaches a function without naming it")
						}
					}
				}
				for _, d := range f.Decls {
					fn, _ := d.(*ast.FuncDecl)
					top := "" // the name of a plain function (no receiver) the node is in
					if fn != nil && fn.Recv == nil {
						top = fn.Name.Name
					}
					lits := 0 // function literals around the node
					var stack []ast.Node
					ast.Inspect(d, func(n ast.Node) bool {
						if n == nil {
							if _, ok := stack[len(stack)-1].(*ast.FuncLit); ok {
								lits--
							}
							stack = stack[:len(stack)-1]
							return true
						}
						stack = append(stack, n)
						if _, ok := n.(*ast.FuncLit); ok {
							lits++
						}
						id, ok := n.(*ast.Ident)
						if !ok {
							return true
						}
						obj := info.Uses[id]
						if c := parserCapability(obj); c != "" {
							if rel == parseFile && top == "check" && lits == 0 && (c == "NewParser" || c == "Parse") {
								if directCall(stack) {
									counts[c]++
								} else {
									bad = append(bad, at(id)+" uses the shell parser's "+c+" as a value, not in a call: an alias would hand the parser out of check")
								}
							} else {
								bad = append(bad, at(id)+" uses the shell parser's "+c+" outside the body of check: check is the only way to the parser")
							}
						}
						if obj != nil && obj == checkObj && !((top == "Check" || top == "check") && lits == 0) {
							bad = append(bad, at(id)+" names check outside Check and check's own loop (or inside a closure): the nested read would run inside a walk")
						} else if obj != nil && obj == checkObj && !directCall(stack) {
							bad = append(bad, at(id)+" names check as a value, not in a call: an alias would let another function run it inside a walk")
						}
						if obj != nil && obj == exported {
							bad = append(bad, at(id)+" names Check inside the package: an entry reached from a walk is a way round check's loop")
						}
						return true
					})
				}
				for id, inst := range info.Instances {
					for i := 0; i < inst.TypeArgs.Len(); i++ {
						if mentionsParser(inst.TypeArgs.At(i), 0) && fset.Position(id.Pos()).Filename == fset.Position(f.Pos()).Filename {
							bad = append(bad, at(id)+" instantiates a generic with the shell parser's type: it reaches the parser without naming it")
						}
					}
				}
			}
		}
	}
	for _, c := range []string{"NewParser", "Parse"} {
		if counts[c] != 1 {
			bad = append(bad, parseFile+" must use the shell parser's "+c+" exactly once, in check; found "+strconv.Itoa(counts[c]))
		}
	}
	sort.Strings(bad)
	return bad
}

// ⛔ Every parse goes through check, and every nested read comes after the
// ancestor's walk: the package is clean, and the gate goes RED on each way found
// by the reviewers (rounds 14-16) to reach the parser or to run `check` inside a
// walk. A gate that no sabotage turns red proves nothing.
func TestEveryParseGoesThroughTheChokePoint(t *testing.T) {
	if bad := chokeProblems(t, ".."); len(bad) != 0 {
		t.Errorf("the module reaches the parser outside check: %v", bad)
	}
	parseGo, err := os.ReadFile("parse.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(parseGo)
	// the exact line the sabotage replaces: the nested text queued, not read
	const queued = "w.pending = append(w.pending, nested{text, dir, w.depth + w.nest + 1})"
	const loop = "fd = check(n.text, n.dir, home, &vb, n.depth)"
	const opening = "parsed := 0"
	for _, s := range []string{queued, loop, opening, "syntax.NewParser(syntax.Variant(v)).Parse("} {
		if strings.Count(src, s) != 1 {
			t.Fatalf("parse.go no longer holds %q exactly once: the sabotages below must be rewritten", s)
		}
	}
	const imp = `import "` + shSyntax + `"` + "\n\n"
	const inline = "if f := (check)(text, dir, w.home, w.b, w.depth+w.nest+1); f.Found() {\n\t\tw.found = f\n\t\treturn\n\t}"
	type sabotage struct {
		parse string            // parse.go, changed
		extra map[string]string // files added, by path under the root
	}
	same := func(files map[string]string) sabotage { return sabotage{src, files} }
	edit := func(old, new string) sabotage { return sabotage{strings.Replace(src, old, new, 1), nil} }
	for name, sab := range map[string]sabotage{
		// a second reader of the parser, under any spelling
		"aliased import":       same(map[string]string{"msgfile/second.go": "package msgfile\n\nimport sh \"" + shSyntax + "\"\n\nvar _ = sh.NewParser\n"}),
		"dot import":           same(map[string]string{"msgfile/second.go": "package msgfile\n\nimport . \"" + shSyntax + "\"\n\nvar _ = NewParser\n"}),
		"plain import":         same(map[string]string{"msgfile/second.go": "package msgfile\n\n" + imp + "var _ = syntax.NewParser\n"}),
		"other package":        same(map[string]string{"cmd/x/main.go": "package main\n\nimport s \"" + shSyntax + "\"\n\nfunc main() { _ = s.NewParser() }\n"}),
		"function value":       same(map[string]string{"other/f.go": "package other\n\n" + imp + "var f = syntax.NewParser\n"}),
		"function value alias": same(map[string]string{"other/f.go": "package other\n\nimport z \"" + shSyntax + "\"\n\nvar mk = z.NewParser\n\nfunc g() { mk() }\n"}),
		"package-level var":    same(map[string]string{"msgfile/second.go": "package msgfile\n\n" + imp + "var ctor = syntax.NewParser\n\nfunc g() { _ = ctor() }\n"}),
		"wrapper in a package": same(map[string]string{"other/w.go": "package other\n\nimport s \"" + shSyntax + "\"\n\nfunc New() *s.Parser { return s.NewParser() }\n"}),
		"type literal":         same(map[string]string{"other/t.go": "package other\n\n" + imp + "var p = &syntax.Parser{}\n"}),
		// the parser given to a function, or taken as a method
		"parser as a parameter": same(map[string]string{"other/p.go": "package other\n\n" + imp + "func f(p *syntax.Parser) { p.Parse(nil, \"\") }\n"}),
		"method expression":     same(map[string]string{"other/m.go": "package other\n\n" + imp + "var m = (*syntax.Parser).Parse\n"}),
		"method value":          same(map[string]string{"other/m.go": "package other\n\n" + imp + "func f() { p := syntax.NewParser(); m := p.Parse; m(nil, \"\") }\n"}),
		// another entry of the dependency that parses, and the ways round a name
		"shell.Fields":                  same(map[string]string{"msgfile/f.go": "package msgfile\n\nimport \"" + shModule + "/v3/shell\"\n\nvar _, _ = shell.Fields(\"a\", nil)\n"}),
		"interp import":                 same(map[string]string{"other/i.go": "package other\n\nimport _ \"" + shModule + "/v3/interp\"\n"}),
		"syntax import in another file": same(map[string]string{"msgfile/s.go": "package msgfile\n\nimport _ \"" + shSyntax + "\"\n"}),
		"generic inferred from the option": same(map[string]string{"other/g.go": "package other\n\n" + imp +
			"func mk[P any](o func(P)) {}\n\nfunc f() { mk(syntax.Variant(syntax.LangBash)) }\n"}),
		"reflect":  same(map[string]string{"msgfile/r.go": "package msgfile\n\nimport _ \"reflect\"\n"}),
		"unsafe":   same(map[string]string{"msgfile/u.go": "package msgfile\n\nimport _ \"unsafe\"\n"}),
		"linkname": same(map[string]string{"other/l.go": "package other\n\nimport _ \"unsafe\"\n\n//go:linkname np " + shSyntax + ".NewParser\nfunc np()\n"}),
		// a helper of parse.go that builds the parser, called from a new file
		"helper in parse.go": {src + "\nfunc helper() *syntax.Parser { return syntax.NewParser() }\n",
			map[string]string{"msgfile/h.go": "package msgfile\n\nfunc g() { helper().Parse(nil, \"\") }\n"}},
		"second construction in parse.go": {src + "\nfunc init() { _ = syntax.NewParser() }\n", nil},
		"second construction in check":    edit(opening, opening+"; _ = syntax.NewParser()"),
		"second Parse in check":           edit(opening, opening+"; _, _ = syntax.NewParser().Parse(nil, \"\")"),
		"another method of the parser":    edit(opening, opening+"; _ = syntax.NewParser().Stmts"),
		// check run inside a walk: the stack of the levels adds up (rounds 14-16)
		"nested check inlined in the walker (the round-15 regression)": edit(queued, inline),
		"plain call in the walker":                                     edit(queued, "check(text, dir, w.home, w.b, w.depth+w.nest+1)"),
		"parenthesized call in a func":                                 same(map[string]string{"msgfile/c.go": "package msgfile\n\nfunc g() { (check)(\"a\", \"/\", \"/h\", nil, 0) }\n"}),
		"check as a function value":                                    same(map[string]string{"msgfile/c.go": "package msgfile\n\nvar chk = check\n"}),
		"function value in a func":                                     same(map[string]string{"msgfile/c.go": "package msgfile\n\nfunc g() { f := check; f(\"a\", \"/\", \"/h\", nil, 0) }\n"}),
		"helper in another file":                                       same(map[string]string{"msgfile/c.go": "package msgfile\n\nfunc g() { check(\"a\", \"/\", \"/h\", nil, 0) }\n"}),
		"defer in a method":                                            same(map[string]string{"msgfile/c.go": "package msgfile\n\nfunc (w *walker) g() { defer check(\"a\", \"/\", \"/h\", nil, 0) }\n"}),
		"closure in check's loop":                                      edit(loop, "func() { "+loop+" }()"),
		"closure in the walk callback":                                 same(map[string]string{"msgfile/c.go": "package msgfile\n\n" + imp + "func g() { syntax.Walk(nil, func(n syntax.Node) bool { check(\"a\", \"/\", \"/h\", nil, 0); return true }) }\n"}),
		// round 17 (opus): the three aliasing mutants inside check, each calling the
		// alias from another file; a reference to check or the parser that is not a
		// call is refused wherever it is.
		"check assigned to a var inside check (a)": {strings.Replace(src, opening, opening+"; recur = check", 1),
			map[string]string{"msgfile/r.go": "package msgfile\n\nvar recur func()\n\nfunc (w *walker) g() { recur() }\n"}},
		"check assigned and called in place of the queue (b)": {strings.Replace(strings.Replace(src, opening, opening+"; recur = check", 1), queued, "recur(text, dir, w.home, w.b, w.depth+w.nest+1)", 1),
			map[string]string{"msgfile/r.go": "package msgfile\n\nvar recur func()\n"}},
		"Parse taken as a value, a second reader (c)": {strings.Replace(src, "syntax.NewParser(syntax.Variant(v)).Parse(", "leak(syntax.NewParser(syntax.Variant(v)).Parse)(", 1),
			map[string]string{"msgfile/r.go": "package msgfile\n\nvar reader func()\n\nfunc leak(f func()) func() { reader = f; return f }\n"}},
		"exported Check from the walker": same(map[string]string{"msgfile/c.go": "package msgfile\n\nfunc (w *walker) g(text string) { Check(text, \"/\", w.home) }\n"}),
	} {
		d := t.TempDir()
		for rel, body := range map[string]string{parseFile: sab.parse} {
			sabotagePut(t, d, rel, body)
		}
		for rel, body := range sab.extra {
			sabotagePut(t, d, rel, body)
		}
		if bad := chokeProblems(t, d); len(bad) == 0 {
			t.Errorf("%s: not detected", name)
		}
	}
}

func sabotagePut(t *testing.T, d, rel, body string) {
	t.Helper()
	p := filepath.Join(d, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
