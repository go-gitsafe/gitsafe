package darwingate

import (
	"strconv"
	"strings"
	"testing"
)

// judgeOne is the Darwin verdict of a module holding go.mod and files.
func judgeOne(t *testing.T, files map[string]string) string {
	t.Helper()
	files["go.mod"] = goMod
	v, err := repo{files: files}.judge(t)
	if err != nil {
		t.Fatal(err)
	}
	return v.Darwin
}

// tags is a constraint that needs n custom tags, built only on darwin when all
// are set and everywhere when none is.
func tags(n int) string {
	var all []string
	for i := range n {
		all = append(all, "t"+strconv.Itoa(i))
	}
	return "(darwin && " + strings.Join(all, " && ") + ") || !t0"
}

// Every subset of the custom tags is a build somebody can ask for.
func TestEverySubsetOfTheCustomTags(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"one tag on and another off", pkg("(a && !b && darwin) || !a"), "a.go is built for darwin"},
		{"+build lines only", "// +build mytag,darwin\n\npackage m\n", "a.go is built for darwin"},
		{"+build lines, one on and one off", "// +build a,!b,darwin !a\n\npackage m\n", "a.go is built for darwin"},
		{"tags behind a comment naming a package", "/*\npackage x\n*/\n\n" + pkg("(a && !b && darwin) || !a"), "a.go is built for darwin"},
		{"as many tags as are tried", pkg(tags(maxCustomTags)), "a.go is built for darwin"},
		{"more tags than are tried", pkg(tags(maxCustomTags + 1)), "a.go has 11 custom build tags"},
		{"more tags than are tried, portable or not", pkg("a || b || c || d || e || f || g || h || i || j || k"), "custom build tags"},
		{"a tag named twice counts once", pkg("a || a || a || a || a || a || a || a || a || a || a"), ""},
		{"a raw string is not a constraint", "package m\n\nvar s = `\n//go:build a || b || c || d || e || f || g || h || i || j || k\n`\n", ""},
		{"runtime.GOOS is outside the rule", "package m\n\nimport \"runtime\"\n\nvar d = runtime.GOOS == \"darwin\"\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := judgeOne(t, map[string]string{"a.go": c.src})
			if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Fatalf("Darwin = %q, want %q", got, c.want)
			}
		})
	}
}

// What the go command compiles is not only .go files.
func TestSourcesThatAreNotGo(t *testing.T) {
	const apple = "#ifdef __APPLE__\nint x;\n#endif\n"
	cgo := func(preamble string) string { return "package m\n\n/*\n" + preamble + "*/\nimport \"C\"\n" }
	for _, c := range []struct{ name, file, src, want string }{
		{"darwin assembly by name", "x_darwin_arm64.s", "", "x_darwin_arm64.s is built for darwin/arm64"},
		{"darwin C by name", "x_darwin.c", "", "x_darwin.c is built for darwin"},
		{"unix C by constraint", "x.c", "//go:build unix\n\nint x;\n", "x.c is built for darwin"},
		{"darwin object by name", "x_darwin_arm64.syso", "\x00", "x_darwin_arm64.syso is built for darwin"},
		{"a darwin header", "p/x_darwin.h", "", "p/x_darwin.h is built for darwin"},
		{"darwin upper-case assembly", "x_darwin.S", "", "x_darwin.S"},
		{"darwin Fortran", "x_darwin.f90", "", "x_darwin.f90"},
		{"darwin SWIG", "x_darwin.swig", "", "x_darwin.swig"},
		{"Objective-C", "x.m", "int x;\n", "x.m is Objective-C"},
		{"Objective-C++", "x.mm", "", "x.mm is Objective-C"},
		{"__APPLE__ in C", "x.c", apple, "x.c tests `__APPLE__`"},
		{"__APPLE__ in a header", "x.h", apple, "x.h tests `__APPLE__`"},
		{"TARGET_OS_ in C++", "x.cpp", "#if TARGET_OS_IPHONE\n#endif\n", "`TARGET_OS_`"},
		{"GOOS_darwin in assembly", "x.s", "#ifdef GOOS_darwin\n#endif\n", "`GOOS_darwin`"},
		{"GOOS_ios in assembly", "x.s", "#ifdef GOOS_ios\n#endif\n", "`GOOS_ios`"},
		{"__APPLE__ in a cgo preamble", "c.go", cgo(apple), "c.go tests `__APPLE__`"},
		{"TARGET_OS_ in a line preamble", "c.go", "package m\n\n// #if TARGET_OS_OSX\n// #endif\nimport \"C\"\n", "`TARGET_OS_`"},
		{"__APPLE__ outside the preamble", "c.go", "package m\n\n// __APPLE__\nvar s = \"__APPLE__\"\n", ""},
		{"portable C", "x.c", "int x;\n", ""},
		{"portable assembly", "x_amd64.s", "", ""},
		{"linux C", "x_linux.c", "", ""},
		{"a plain object", "x.syso", "__APPLE__", ""},
		{"not a source", "notes_darwin.txt", "__APPLE__", ""},
		{"ignored directory", "testdata/x.m", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := judgeOne(t, map[string]string{"a.go": pkg(""), c.file: c.src})
			if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Fatalf("Darwin = %q, want %q", got, c.want)
			}
		})
	}
}

// A file that is not Go is read with the same checks as one that is.
func TestASourceThatIsNotGoMustBeRead(t *testing.T) {
	files := map[string]string{"go.mod": goMod, "x.c": "int x;\n"}
	_, err := repo{files: files, archive: map[string]string{"go.mod": goMod}}.judge(t)
	if err == nil || !strings.Contains(err.Error(), "does not hold 1 source file") {
		t.Fatalf("left out: %v", err)
	}
	_, err = repo{files: files, archive: map[string]string{"x.c": "int y;\n"}}.judge(t)
	if err == nil || !strings.Contains(err.Error(), "is not the file in the tree") {
		t.Fatalf("rewritten: %v", err)
	}
	v, err := repo{files: files, modes: map[string]string{"x.c": "120000"}}.judge(t)
	if err != nil || !strings.Contains(v.Darwin, "symbolic link") {
		t.Fatalf("a link: %+v %v", v, err)
	}
}

func TestHurdAndZosAreOtherGOOS(t *testing.T) {
	// Built for every GOOS but these two.
	for _, goos := range []string{"hurd", "zos"} {
		if got := File("a.go", []byte(pkg("!"+goos))); !strings.Contains(got, "not for "+goos) {
			t.Errorf("!%s: %q", goos, got)
		}
	}
}
