package darwingate

import (
	"strconv"
	"strings"
	"testing"
)

const appleOnly = "#ifdef __APPLE__\nint x;\n#endif\n"

func preamble(c string) string { return "package m\n\n/*\n" + c + "*/\nimport \"C\"\n" }

// Apple's compilers define more than __APPLE__.
func TestEveryAppleMacro(t *testing.T) {
	for _, macro := range []string{"__MACH__", "__APPLE_CC__", "__ENVIRONMENT_MAC_OS_X_VERSION_MIN_REQUIRED__", "__ENVIRONMENT_IPHONE_OS_VERSION_MIN_REQUIRED__"} {
		src := "#ifdef " + macro + "\n#endif\n"
		for file, content := range map[string]string{"x.c": src, "c.go": preamble(src)} {
			if got := judgeOne(t, map[string]string{file: content}); !strings.HasPrefix(got, file+" tests `__") {
				t.Errorf("%s in %s: %q", macro, file, got)
			}
		}
	}
}

// A backslash at the end of a line hides nothing from the preprocessor.
func TestASplitLineIsJoined(t *testing.T) {
	for _, src := range []string{"#ifdef __APP\\\nLE__\n#endif\n", "#ifdef __APP\\\r\nLE__\r\n#endif\r\n"} {
		if got := judgeOne(t, map[string]string{"x.c": src}); got != "x.c tests `__APPLE__`" {
			t.Errorf("%q: %q", src, got)
		}
	}
}

// What a quoted include pulls in is compiled, so it is read.
func TestQuotedIncludesAreFollowed(t *testing.T) {
	const outside = "which is not a file of the module"
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // a substring of Darwin; "" means not darwin-specific
	}{
		{"an .inc file", map[string]string{"x.c": "#include \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests `__APPLE__`"},
		{"a portable .inc file", map[string]string{"x.c": "#include \"impl.inc\"\n", "impl.inc": "int y;\n"}, ""},
		{"#import", map[string]string{"x.h": "#import \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"#include_next", map[string]string{"x.h": "#include_next \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"from a cgo preamble", map[string]string{"c.go": preamble("#include \"impl.inc\"\n"), "impl.inc": appleOnly}, "impl.inc tests"},
		{"from a line preamble", map[string]string{"c.go": "package m\n\n// #include \"impl.inc\"\nimport \"C\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"from assembly", map[string]string{"x_amd64.s": "#include \"impl.inc\"\n", "impl.inc": "#ifdef GOOS_darwin\n#endif\n"}, "impl.inc tests `GOOS_darwin`"},
		{"under testdata", map[string]string{"x.c": "#include \"testdata/apple.c\"\n", "testdata/apple.c": appleOnly}, "testdata/apple.c tests"},
		{"under an _ directory", map[string]string{"c.go": preamble("#include \"_csrc/apple.c\"\n"), "_csrc/apple.c": appleOnly}, "_csrc/apple.c tests"},
		{"beside the includer", map[string]string{"p/x.c": "#include \"impl.inc\"\n", "p/impl.inc": appleOnly, "impl.inc": ""}, "p/impl.inc tests"},
		{"up and inside the module", map[string]string{"p/x.c": "#include \"../impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"an include of an include", map[string]string{"x.c": "#include \"_a/b.inc\"\n", "_a/b.inc": "#include \"c.def\"\n", "_a/c.def": appleOnly}, "_a/c.def tests"},
		{"a cycle", map[string]string{"x.h": "#include \"y.inc\"\n", "y.inc": "#include \"x.h\"\n#include \"y.inc\"\n"}, ""},
		{"a cycle outside the sources", map[string]string{"x.c": "#include \"a.inc\"\n", "a.inc": "#include \"b.inc\"\n", "b.inc": "#include \"a.inc\"\n"}, ""},
		{"not in the module", map[string]string{"x.c": "#include \"gone.h\"\n"}, "x.c includes \"gone.h\", " + outside},
		{"a directory", map[string]string{"x.c": "#include \"p\"\n", "p/y.c": ""}, outside},
		{"an empty name", map[string]string{"x.c": "#include \"\"\n"}, outside},
		{"above the module", map[string]string{"x.c": "#include \"../x.inc\"\n", "x.inc": ""}, "x.c includes \"../x.inc\", " + outside},
		{"above and back", map[string]string{"p/x.c": "#include \"../../m/x.inc\"\n", "m/x.inc": ""}, outside},
		{"an absolute path", map[string]string{"x.c": "#include \"/x.inc\"\n", "x.inc": ""}, outside},
		{"into a nested module", map[string]string{"x.c": "#include \"sub/x.inc\"\n", "sub/go.mod": goMod, "sub/x.inc": ""}, outside},
		{"a computed include", map[string]string{"x.c": "#define H \"x.inc\"\n#include H\n"}, "x.c has an include that names no file: \"H\""},
		{"a name never closed", map[string]string{"x.c": "#include \"x.inc\n", "x.inc": ""}, "names no file"},
		{"angle brackets", map[string]string{"x.c": "#include <stdlib.h>\n# include <gone.h>\n"}, ""},
		{"a word that only starts so", map[string]string{"x.c": "#includes \"gone.h\"\n#define included 1\n"}, ""},
		{"spaces and comments around #", map[string]string{"x.c": "  /* a */ # /* b */ include/* c */\"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"after the end of a comment", map[string]string{"x.c": "/*\n a */ #include \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"after a byte order mark", map[string]string{"x.c": "\ufeff#include \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"a split directive", map[string]string{"x.c": "#inc\\\nlude \"impl.inc\"\n", "impl.inc": appleOnly}, "impl.inc tests"},
		{"Objective-C by include", map[string]string{"x.c": "#include \"_a/y.m\"\n", "_a/y.m": ""}, "_a/y.m is Objective-C"},
		{"Go file included as C", map[string]string{"x.c": "#include \"y.go\"\n", "y.go": "package m\n\n// __APPLE__\n"}, "y.go tests"},
		{"an object is not C text", map[string]string{"x.syso": "#include \"gone.h\"\n"}, ""},
		{"the toolchain's assembly headers", map[string]string{"x_amd64.s": "#include \"textflag.h\"\n#include \"funcdata.h\"\n#include \"go_asm.h\"\n#include \"asm_amd64.h\"\n#include \"asm_ppc64x.h\"\n#include \"asm_riscv64.h\"\n"}, ""},
		{"a module's own textflag.h", map[string]string{"x_amd64.s": "#include \"textflag.h\"\n", "textflag.h": "#ifdef GOOS_ios\n#endif\n"}, "textflag.h tests"},
		{"textflag.h is for assembly", map[string]string{"x.c": "#include \"textflag.h\"\n"}, outside},
		{"cgo's export header", map[string]string{"x.c": "#include \"_cgo_export.h\"\n", "c.go": preamble("#include \"_cgo_export.h\"\n")}, ""},
		{"a link on the way", map[string]string{"x.c": "#include \"_l/x.inc\"\n", "_l": "_d"}, "crosses the symbolic link _l"},
		{"a link left again", map[string]string{"x.c": "#include \"_l/../x.inc\"\n", "_l": "_d/e", "x.inc": ""}, "crosses the symbolic link _l"},
		{"a link itself", map[string]string{"x.c": "#include \"_l\"\n", "_l": "y.inc"}, "crosses the symbolic link _l"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.files["a.go"] = pkg("")
			c.files["go.mod"] = goMod
			v, err := repo{files: c.files, modes: map[string]string{"_l": "120000"}}.judge(t)
			if err != nil {
				t.Fatal(err)
			}
			if got := v.Darwin; (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Fatalf("Darwin = %q, want %q", got, c.want)
			}
		})
	}
}

// chain is x.c including 1.inc, which includes 2.inc, down to n.inc.
func chain(n int) map[string]string {
	files := map[string]string{"x.c": "#include \"1.inc\"\n"}
	for i := 1; i < n; i++ {
		files[strconv.Itoa(i)+".inc"] = "#include \"" + strconv.Itoa(i+1) + ".inc\"\n"
	}
	files[strconv.Itoa(n)+".inc"] = "int y;\n"
	return files
}

func TestIncludesAreBoundedInDepth(t *testing.T) {
	if got := judgeOne(t, chain(maxIncludeDepth)); got != "" {
		t.Errorf("at the bound: %q", got)
	}
	want := strconv.Itoa(maxIncludeDepth) + ".inc includes \"" + strconv.Itoa(maxIncludeDepth+1) + ".inc\", more than "
	if got := judgeOne(t, chain(maxIncludeDepth+1)); !strings.HasPrefix(got, want) {
		t.Errorf("past the bound: %q", got)
	}
}

// A name longer than any path is not walked part by part.
func TestIncludeNamesAreBounded(t *testing.T) {
	const tail = "x.inc"
	long := strings.Repeat("./", (maxIncludeName-len(tail))/2) + "/" + tail
	if len(long) != maxIncludeName {
		t.Fatal(len(long))
	}
	files := map[string]string{"x.c": "#include \"" + long + "\"\n", tail: ""}
	if got := judgeOne(t, files); got != "" {
		t.Errorf("at the bound: %q", got)
	}
	files = map[string]string{"x.c": "#include \"." + long + "\"\n", tail: ""}
	if got := judgeOne(t, files); !strings.HasSuffix(got, "which is not a file of the module") {
		t.Errorf("past the bound: %.80q", got)
	}
}

// The archive is downloaded once per inclusion level, and no more.
func TestOneDownloadPerInclusionLevel(t *testing.T) {
	for want, files := range map[int]map[string]string{
		1: {"x.c": "int x;\n"},
		2: {"x.c": "#include \"y.inc\"\n", "y.inc": "int y;\n"},
	} {
		files["go.mod"] = goMod
		n := 0
		if v, err := (repo{files: files, downloads: &n}).judge(t); err != nil || v.Darwin != "" {
			t.Fatalf("%d: %q, %v", want, v.Darwin, err)
		}
		if n != want {
			t.Errorf("%d downloads, want %d", n, want)
		}
	}
}

// A name that leaves the module is refused there and then, even if the tree were
// to list what it points at: git cannot hold such a path, a listing can claim to.
func TestAnIncludeCannotLeaveTheModule(t *testing.T) {
	for _, name := range []string{"..", "../x.inc", "d/../../x.inc"} {
		tree := map[string]treeEntry{"..": {Type: "blob"}, "../x.inc": {Type: "blob"}}
		if target, why := resolve("x.c", name, tree, nil); target != "" || why != "which is not a file of the module" {
			t.Errorf("%q: %q, %q", name, target, why)
		}
	}
}

// An included file is read with the same checks as a source.
func TestAnIncludedFileMustBeRead(t *testing.T) {
	files := map[string]string{"go.mod": goMod, "x.c": "#include \"x.inc\"\n", "x.inc": "int x;\n"}
	_, err := repo{files: files, archive: map[string]string{"x.c": files["x.c"]}}.judge(t)
	if err == nil || !strings.Contains(err.Error(), "does not hold 1 source file") {
		t.Fatalf("left out: %v", err)
	}
	_, err = repo{files: files, archive: map[string]string{"x.c": files["x.c"], "x.inc": "int y;\n"}}.judge(t)
	if err == nil || !strings.Contains(err.Error(), "is not the file in the tree") {
		t.Fatalf("rewritten: %v", err)
	}
}
