// Package darwingate decides whether the module at a commit has darwin-specific
// code, shared by ghmerge and ghrelease so there is one definition of the rule.
//
// # The rule
//
// A module (a go.mod at the root of the repository) is darwin-specific when
//
//   - some source file (.go, assembly, C, C++, Fortran, SWIG, .syso, headers)
//     is built for GOOS darwin or ios but NOT for at least one other GOOS, at the
//     same GOARCH and cgo setting, under some subset of its custom build tags; or
//   - some cgo preamble holds a `#cgo darwin` or `#cgo ios` directive; or
//   - some C, C++, assembly or other non-Go source, or cgo preamble, names
//     __APPLE__, __APPLE_CC__, __MACH__, __ENVIRONMENT_, TARGET_OS_,
//     GOOS_darwin or GOOS_ios; or
//   - some file one of those quote-includes (#include "x", #import "x") does,
//     or such a file includes one that does, and so on; or an include cannot be
//     followed: it names no file of the module, crosses a symbolic link, is
//     computed by a macro, or is more than maxIncludeDepth includes deep; or
//   - there is Objective-C (.m, .mm); or
//   - some file has more than maxCustomTags custom build tags: its subsets are
//     not all tried, so it is not known to be portable.
//
// This counts `_unix.go`, `//go:build unix` and `!windows` on purpose: files
// built that way have hidden darwin-differing system calls before. vendor/,
// testdata/, nested modules, and the files and directories the go command
// ignores (a leading "." or "_") are not the module's code. A runtime.GOOS test
// inside a portable file is outside the rule: it is compiled and vetted on every
// system.
//
// A quoted include is looked for beside the file that includes it, whatever
// the extension or directory of what it names (testdata/ and "_" ones too).
// One found only through -I or -iquote is therefore not followed, and makes the
// module darwin-specific; the headers the go command supplies itself
// (textflag.h and its neighbours for assembly, _cgo_export.h) are exempt when
// the module has no such file. Angle-bracket includes name system headers and
// are left alone, as is a module header reached that way through -I. So are
// SWIG's %include and a token assembled by ## pasting.
//
// A darwin-specific module needs a successful macOS job before it is merged.
// Any other module does not, and a macOS job no runner acquired does not hold
// it back. A repository with no go.mod at its root is not judged at all.
//
// Sources, opened before this was written:
//
//   - https://pkg.go.dev/go/build: Context.MatchFile "reports whether the file
//     with the given name in the given directory matches the context and would
//     be included in a Package created by ImportDir of that directory", through
//     Context.OpenFile.
//   - `go help buildconstraint` (Go 1.27.5): the _GOOS and _GOARCH filename
//     suffixes, `"unix", if GOOS is a Unix or Unix-like system`, and "Using
//     GOOS=ios matches build tags and files as for GOOS=darwin in addition to
//     ios tags and files".
//   - https://pkg.go.dev/go/build/constraint: Parse and the Expr types, used
//     here only to NAME a file's custom tags; MatchFile does the evaluating.
//   - https://pkg.go.dev/cmd/cgo: a #cgo directive "can include a list of build
//     constraints limiting its effect to systems satisfying one of the
//     constraints", in the preamble, the comment immediately before
//     `import "C"`.
//   - https://gcc.gnu.org/onlinedocs/cpp/Search-Path.html: #include "file" is
//     searched first "relative to the directory of the current file".
//   - llvm-project 400eed158e39, clang/lib/Basic/Targets/OSTargets.cpp:
//     getAppleMachODefines (__APPLE__, __APPLE_CC__, __MACH__) and
//     getDarwinDefines (__ENVIRONMENT_*_VERSION_MIN_REQUIRED__). TARGET_OS_ is
//     Apple's TargetConditionals.h, GOOS_* the go command's assembler flags.
//   - $GOROOT/pkg/include (Go 1.27.5): asm_amd64.h, asm_ppc64x.h,
//     asm_riscv64.h, funcdata.h, textflag.h.
//   - GitHub REST, "Get a tree" (recursive, "truncated") and "Download a
//     repository archive (tar)".
//
// The archive is checked against the tree: an archive can leave files out
// (.gitattributes export-ignore) or rewrite them (export-subst), and a file that
// was not read must not count as a file that is portable.
package darwingate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/waiver"
)

// Help is the rule as ghmerge and ghrelease print it in --help.
const Help = "A macOS job must have succeeded on the head only when the module has darwin-specific code: " +
	"a source file (Go, assembly, C, C++, .syso...) built for darwin or ios but not for some other GOOS " +
	"(_darwin.go, _unix.go, //go:build unix, !windows) under some set of its build tags, " +
	"Objective-C, __APPLE__, __MACH__ or TARGET_OS_ in C or a cgo preamble, or a #cgo darwin/ios directive. " +
	"Quoted #include files are read too, wherever they are in the module (angle-bracket ones are not); " +
	"one that cannot be followed counts as darwin-specific. " +
	"Otherwise vendor/, testdata/ and nested modules do not count, nor do runtime.GOOS tests. " +
	"Otherwise a macOS job no runner acquired does not block."

// Verdict is what the module at one commit is.
type Verdict struct {
	// Module is false when the repository has no go.mod at its root.
	Module bool
	// Darwin names one darwin-specific file and why, or is "" when there is none.
	Darwin string
}

// Bounds on what is read from a repository: it is untrusted input.
var (
	maxArchive  int64 = 1 << 30  // decompressed bytes of the whole archive
	maxSource   int64 = 16 << 20 // one source file
	httpTimeout       = 5 * time.Minute
)

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// Judge reads the tree and the archive of repo at sha. An error means the module
// was NOT read, which is neither verdict.
func Judge(get waiver.Getter, api, bearer, repo, sha string) (Verdict, error) {
	var tree struct {
		Tree      []treeEntry `json:"tree"`
		Truncated bool        `json:"truncated"`
	}
	if err := get(fmt.Sprintf("%s/repos/%s/git/trees/%s?recursive=1", api, repo, sha), &tree); err != nil {
		return Verdict{}, fmt.Errorf("reading the tree of %s: %w", sha, err)
	}
	if tree.Truncated {
		return Verdict{}, fmt.Errorf("the tree of %s is truncated, so not every file is known", sha)
	}
	if len(tree.Tree) == 0 {
		return Verdict{}, fmt.Errorf("GitHub answered no file at all for the tree of %s", sha)
	}
	module := false
	var nested []string
	for _, e := range tree.Tree {
		if e.Type != "blob" || path.Base(e.Path) != "go.mod" {
			continue
		}
		if e.Path == "go.mod" {
			module = true
		} else {
			nested = append(nested, path.Dir(e.Path)+"/")
		}
	}
	if !module {
		return Verdict{}, nil
	}
	want := map[string]string{}
	all := map[string]treeEntry{}
	for _, e := range tree.Tree {
		all[e.Path] = e
	}
	for _, e := range tree.Tree {
		if e.Type != "blob" || !ours(e.Path, nested) {
			continue
		}
		if e.Mode == "120000" {
			// A link's content is its target, not source: it cannot be judged.
			return Verdict{Module: true, Darwin: e.Path + " is a symbolic link, which cannot be judged"}, nil
		}
		want[e.Path] = e.SHA
	}
	why, err := scan(api, bearer, repo, sha, want, all, nested)
	if err != nil {
		return Verdict{}, err
	}
	return Verdict{Module: true, Darwin: why}, nil
}

// sourceExt are the extensions of the files the go command builds (go/build),
// and .mm, which cgo programs carry beside .m.
var sourceExt = []string{".go", ".s", ".S", ".sx", ".c", ".cc", ".cpp", ".cxx", ".m", ".mm",
	".h", ".hh", ".hpp", ".hxx", ".f", ".F", ".for", ".f90", ".syso", ".swig", ".swigcxx"}

// ours reports whether p is a source file of the root module.
func ours(p string, nested []string) bool {
	if !slices.Contains(sourceExt, path.Ext(p)) {
		return false
	}
	for _, n := range nested {
		if strings.HasPrefix(p, n) {
			return false
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == "vendor" || part == "testdata" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return false
		}
	}
	return true
}

// scan judges every wanted file, then what they include, one download of the
// archive for each level of inclusion. It returns the reason of the first
// darwin-specific file of the shallowest level in path order, "" when there is
// none.
func scan(api, bearer, repo, sha string, want map[string]string, tree map[string]treeEntry, nested []string) (string, error) {
	// asC are the files already read, or about to be, as C text.
	asC := map[string]bool{}
	for name := range want {
		asC[name] = path.Ext(name) != ".go" && path.Ext(name) != ".syso"
	}
	for depth := 0; ; depth++ {
		found := map[string]string{}
		next := map[string]string{}
		left, err := read(api, bearer, repo, sha, want, func(name string, src []byte) {
			var why, text string
			if depth == 0 {
				why, text = File(name, src), cText(name, src)
			} else {
				why, text = included(name, src), string(src)
			}
			if why != "" {
				found[name] = why
				return
			}
			names, why := quoted(text)
			for _, n := range names {
				target, bad := resolve(name, n, tree, nested)
				switch {
				case bad != "":
					why = fmt.Sprintf("includes %q, %s", n, bad)
				case target == "" || asC[target]:
				case depth == maxIncludeDepth:
					why = fmt.Sprintf("includes %q, more than %d includes deep", n, maxIncludeDepth)
				default:
					asC[target] = true
					next[target] = tree[target].SHA
				}
			}
			if why != "" {
				found[name] = why
			}
		})
		if err != nil {
			return "", err
		}
		if len(found) > 0 {
			first := slices.Sorted(maps.Keys(found))[0]
			return first + " " + found[first], nil
		}
		if len(left) > 0 {
			return "", fmt.Errorf("the archive of %s does not hold %d source file(s) the tree lists, such as %s (export-ignore, or cut short)",
				sha, len(left), slices.Sorted(maps.Keys(left))[0])
		}
		if len(next) == 0 {
			return "", nil
		}
		want = next
	}
}

// included is File for a file that is read because another includes it: it is C
// text whatever its name says.
func included(name string, src []byte) string {
	if ext := path.Ext(name); ext == ".m" || ext == ".mm" {
		return "is Objective-C, which is darwin by nature"
	}
	return darwinToken(src)
}

// cText is what of a source file a C preprocessor or assembler reads.
func cText(name string, src []byte) string {
	switch path.Ext(name) {
	case ".go":
		var text strings.Builder
		f, _ := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly|parser.ParseComments)
		for _, doc := range preambles(f) {
			text.WriteString(doc.Text())
		}
		return text.String()
	case ".syso":
		return ""
	}
	return string(src)
}

// includeLine matches an include directive, comments around it and all, and
// captures what follows the directive's name.
var includeLine = regexp.MustCompile(`(?m)^(?:[^\n]*?\*/)?(?:[ \t]|/\*.*?\*/)*#(?:[ \t]|/\*.*?\*/)*(?:include_next|include|import)\b(?:[ \t]|/\*.*?\*/)*([^\n]*)`)

// splice joins the lines a backslash continues, as a preprocessor does first.
var splice = strings.NewReplacer("\\\r\n", "", "\\\n", "")

// quoted returns the names of the quoted includes of C text, and why the text
// pulls in something that cannot be followed.
func quoted(text string) (names []string, why string) {
	text = strings.TrimPrefix(splice.Replace(text), "\ufeff")
	for _, m := range includeLine.FindAllStringSubmatch(text, -1) {
		arg := strings.TrimSpace(m[1])
		if strings.HasPrefix(arg, "<") {
			continue
		}
		rest, opened := strings.CutPrefix(arg, `"`)
		name, _, closed := strings.Cut(rest, `"`)
		if !opened || !closed {
			return nil, fmt.Sprintf("has an include that names no file: %q", arg)
		}
		names = append(names, name)
	}
	return names, ""
}

// asmHeaders are the headers the go command supplies to assembly, and go_asm.h,
// which it generates.
var asmHeaders = []string{"asm_amd64.h", "asm_ppc64x.h", "asm_riscv64.h", "funcdata.h", "go_asm.h", "textflag.h"}

// resolve finds the file of the module that from includes as name. It returns ""
// and "" for a header the go command supplies, and why when there is no saying
// what is included.
func resolve(from, name string, tree map[string]treeEntry, nested []string) (target, why string) {
	const outside = "which is not a file of the module"
	if len(name) > maxIncludeName || path.IsAbs(name) {
		return "", outside
	}
	// One part at a time: "link/.." is not where it looks to be.
	at := path.Dir(from)
	for _, part := range strings.Split(name, "/") {
		at = path.Join(at, part)
		if at == ".." || strings.HasPrefix(at, "../") {
			return "", outside
		}
		if tree[at].Mode == "120000" {
			return "", "which crosses the symbolic link " + at
		}
	}
	if tree[at].Type != "blob" {
		asm := slices.Contains([]string{".s", ".S", ".sx", ".h"}, path.Ext(from))
		if name == "_cgo_export.h" || asm && slices.Contains(asmHeaders, name) {
			return "", ""
		}
		return "", outside
	}
	if slices.ContainsFunc(nested, func(n string) bool { return strings.HasPrefix(at, n) }) {
		return "", outside
	}
	return at, ""
}

// read downloads the archive and hands every wanted file to each, checked
// against the tree. It returns the wanted files the archive does not hold.
func read(api, bearer, repo, sha string, want map[string]string, each func(name string, src []byte)) (map[string]string, error) {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/repos/%s/tarball/%s", api, repo, sha), nil)
	if err != nil {
		return nil, err
	}
	// net/http drops this header on a redirect to another host, which is where
	// the archive itself is served from.
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := (&http.Client{Timeout: httpTimeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("downloading the archive of %s: %w", sha, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading the archive of %s: GitHub answered %s", sha, resp.Status)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading the archive of %s: %w", sha, err)
	}
	bounded := &io.LimitedReader{R: gz, N: maxArchive}
	tr := tar.NewReader(bounded)
	left := maps.Clone(want)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the archive of %s: %w", sha, err)
		}
		// GitHub puts every entry under one directory, "<owner>-<repo>-<sha>/".
		_, name, _ := strings.Cut(h.Name, "/")
		blob, ok := left[name]
		if !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxSource {
			return nil, fmt.Errorf("%s is %d bytes, more than the %d read from one file", name, h.Size, maxSource)
		}
		src, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("reading %s from the archive: %w", name, err)
		}
		if got := blobSHA(src); got != blob {
			return nil, fmt.Errorf("%s in the archive is not the file in the tree (export-subst?): %s, want %s", name, got, blob)
		}
		delete(left, name)
		each(name, src)
	}
	return left, nil
}

// blobSHA is git's object id of a blob holding b.
func blobSHA(b []byte) string {
	h := sha1.New()
	io.WriteString(h, "blob "+strconv.Itoa(len(b))+"\x00")
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

var otherGOOS = []string{"aix", "android", "dragonfly", "freebsd", "hurd", "illumos", "js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos"}

// maxCustomTags bounds the custom build tags of one file whose subsets are all
// tried (1024 of them). A file naming more is darwin-specific: not tried is not
// portable.
const maxCustomTags = 10

// File says why the source src, named name, is darwin-specific, or "". A file
// whose constraints cannot be read is darwin-specific: unread is not portable.
func File(name string, src []byte) string {
	switch path.Ext(name) {
	case ".go":
		if why := cgoDarwin(src); why != "" {
			return why
		}
	case ".m", ".mm":
		// By its extension: go/build does not even list .mm.
		return "is Objective-C, which is darwin by nature"
	case ".syso":
		// An object file: only its name says where it is linked.
	default:
		if why := darwinToken(src); why != "" {
			return why
		}
	}
	releases := make([]string, 0, 99)
	for i := 1; i <= 99; i++ {
		releases = append(releases, "go1."+strconv.Itoa(i))
	}
	custom := customTags(src)
	if len(custom) > maxCustomTags {
		return fmt.Sprintf("has %d custom build tags, more than the %d whose subsets are all tried", len(custom), maxCustomTags)
	}
	base := path.Base(name)
	// Every subset: one tag on and another off can be what leaves only darwin.
	for set := range 1 << len(custom) {
		var tags []string
		for i, tag := range custom {
			if set&(1<<i) != 0 {
				tags = append(tags, tag)
			}
		}
		for _, arch := range []string{"amd64", "arm64"} {
			for _, cgo := range []bool{true, false} {
				match := func(goos string) (bool, error) {
					c := build.Context{GOOS: goos, GOARCH: arch, CgoEnabled: cgo, Compiler: "gc", BuildTags: tags, ReleaseTags: releases,
						OpenFile: func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }}
					return c.MatchFile(".", base)
				}
				for _, goos := range []string{"darwin", "ios"} {
					ok, err := match(goos)
					if err != nil {
						return fmt.Sprintf("has build constraints that cannot be read: %v", err)
					}
					if !ok {
						continue
					}
					for _, other := range otherGOOS {
						// The error would be the one darwin's answer just did not have.
						if ok, _ := match(other); !ok {
							return fmt.Sprintf("is built for %s/%s and not for %s/%s", goos, arch, other, arch)
						}
					}
				}
			}
		}
	}
	return ""
}

// notCustom are the tags the go command sets by itself (and "ignore", which by
// convention nobody sets): setting one of them here would change the question.
var notCustom = append([]string{"darwin", "ios", "unix", "cgo", "gc", "gccgo", "ignore",
	"386", "amd64", "arm", "arm64", "loong64", "mips", "mipsle", "mips64", "mips64le", "ppc64", "ppc64le", "riscv64", "s390x", "wasm"}, otherGOOS...)

// customTags names, once each, the tags of src's //go:build and // +build lines
// that only a -tags flag sets.
func customTags(src []byte) []string {
	// Constraints stand before the package clause. The parser finds it: a line of
	// a comment may start with "package " too. A file that does not parse as Go
	// is read whole.
	fset := token.NewFileSet()
	if f, err := parser.ParseFile(fset, "", src, parser.PackageClauseOnly); err == nil {
		src = src[:fset.Position(f.Package).Offset]
	}
	var tags []string
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if !constraint.IsGoBuild(line) && !constraint.IsPlusBuild(line) {
			continue
		}
		// A line that does not parse is MatchFile's to report.
		if x, err := constraint.Parse(line); err == nil {
			walk(x, func(tag string) {
				if !slices.Contains(notCustom, tag) && !strings.HasPrefix(tag, "go1.") {
					tags = append(tags, tag)
				}
			})
		}
	}
	slices.Sort(tags)
	return slices.Compact(tags)
}

// maxIncludeDepth bounds how many includes deep a file is read: a deeper one is
// not read, so the module is not known to be portable.
const maxIncludeDepth = 16

// maxIncludeName bounds the name of one include, which is walked part by part.
const maxIncludeName = 4096

// darwinTokens are how C, C++ and Go assembly ask whether they are built for an
// Apple system.
var darwinTokens = []string{"__APPLE__", "__APPLE_CC__", "__MACH__", "__ENVIRONMENT_", "TARGET_OS_", "GOOS_darwin", "GOOS_ios"}

func darwinToken(src []byte) string {
	text := splice.Replace(string(src))
	for _, t := range darwinTokens {
		if strings.Contains(text, t) {
			return "tests `" + t + "`"
		}
	}
	return ""
}

func walk(x constraint.Expr, tag func(string)) {
	switch x := x.(type) {
	case *constraint.TagExpr:
		tag(x.Tag)
	case *constraint.NotExpr:
		walk(x.X, tag)
	case *constraint.AndExpr:
		walk(x.X, tag)
		walk(x.Y, tag)
	case *constraint.OrExpr:
		walk(x.X, tag)
		walk(x.Y, tag)
	}
}

// cgoDarwin reads the preamble of `import "C"` (its #cgo lines, and the C tokens
// that ask for an Apple system) and nothing else of the file: "darwin" in a
// string or an ordinary comment says nothing.
func cgoDarwin(src []byte) string {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		if bytes.Contains(src, []byte(`import "C"`)) {
			return fmt.Sprintf("imports C and does not parse: %v", err)
		}
		return ""
	}
	for _, doc := range preambles(f) {
		// The comments as written: Text drops some lines that look like directives.
		for _, c := range doc.List {
			if why := darwinToken([]byte(c.Text)); why != "" {
				return why
			}
		}
		for _, line := range strings.Split(doc.Text(), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[0] != "#cgo" {
				continue
			}
			for _, word := range fields[1:] {
				if strings.Contains(word, ":") {
					break // NAME: the constraints are over, the flags begin.
				}
				for _, term := range strings.Split(word, ",") {
					if term == "darwin" || term == "ios" {
						return "has a `#cgo " + term + "` directive"
					}
				}
			}
		}
	}
	return ""
}

// preambles are the comments immediately before each `import "C"` of f.
func preambles(f *ast.File) (docs []*ast.CommentGroup) {
	for _, spec := range f.Imports {
		if spec.Path.Value != `"C"` {
			continue
		}
		doc := spec.Doc
		if doc == nil {
			// `import "C"` without parentheses: the comment belongs to the declaration.
			for _, d := range f.Decls {
				if g, ok := d.(*ast.GenDecl); ok && slices.Contains(g.Specs, ast.Spec(spec)) {
					doc = g.Doc
				}
			}
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
	return docs
}

// IsMacOS reports whether a job asked for a macOS runner, from its runs-on
// labels: structure, never the job's name.
func IsMacOS(labels []string) bool {
	return slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(strings.ToLower(l), "macos") })
}

// NotAcquiredMacOS reports whether j is a macOS job no runner ever acquired: it
// ended with no runner and not one step.
func NotAcquiredMacOS(j waiver.Job) bool {
	ok, _ := waiver.NeverStarted(j)
	return ok && len(j.Steps) == 0 && j.Conclusion != "timed_out" && IsMacOS(j.Labels)
}
