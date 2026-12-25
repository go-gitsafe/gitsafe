package darwingate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-gitsafe/gitsafe/waiver"
)

const goMod = "module example.org/m\n\ngo 1.27\n"

// repo is a fake GitHub serving one commit: its tree and its archive, both made
// from files unless a test says otherwise.
type repo struct {
	files     map[string]string
	modes     map[string]string
	archive   map[string]string // nil: files
	raw       []byte            // nil: an archive of archive
	truncated bool
	treeErr   error
	status    int
	downloads *int // nil: not counted
}

func (f repo) judge(t *testing.T) (Verdict, error) {
	t.Helper()
	if f.downloads == nil {
		f.downloads = new(int)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// One download per inclusion level: a Judge that asks for more never stops.
		if *f.downloads++; *f.downloads > maxIncludeDepth+1 {
			t.Errorf("download %d of the archive", *f.downloads)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Path != "/repos/o/r/tarball/abc" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("asked %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		if f.raw != nil {
			w.Write(f.raw)
			return
		}
		in := f.archive
		if in == nil {
			in = f.files
		}
		w.Write(archive(t, in))
	}))
	t.Cleanup(s.Close)
	get := func(u string, into any) error {
		if f.treeErr != nil {
			return f.treeErr
		}
		if u != s.URL+"/repos/o/r/git/trees/abc?recursive=1" {
			t.Errorf("asked %s", u)
		}
		var entries []treeEntry
		for _, p := range slices.Sorted(maps.Keys(f.files)) {
			mode := f.modes[p]
			if mode == "" {
				mode = "100644"
			}
			entries = append(entries, treeEntry{Path: p, Mode: mode, Type: "blob", SHA: blobSHA([]byte(f.files[p]))})
		}
		b, _ := json.Marshal(map[string]any{"tree": entries, "truncated": f.truncated})
		return json.Unmarshal(b, into)
	}
	return judged(t, get, s.URL)
}

// judged is Judge held to its contract: whatever cannot be read is answered with
// an error, so a crash fails the assertion here and names the input.
func judged(t *testing.T, get waiver.Getter, api string) (v Verdict, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("Judge of %q crashed where it must refuse: %v", api, r)
			err = errors.New("crashed")
		}
	}()
	return Judge(get, api, "tok", "o/r", "abc")
}

// archive is what GitHub's tarball endpoint sends: a gzipped tar with every file
// under one directory.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(tw.WriteHeader(&tar.Header{Name: "o-r-abc/", Typeflag: tar.TypeDir, Mode: 0o755}))
	for _, p := range slices.Sorted(maps.Keys(files)) {
		must(tw.WriteHeader(&tar.Header{Name: "o-r-abc/" + p, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(files[p]))}))
		_, err := io.WriteString(tw, files[p])
		must(err)
	}
	must(tw.Close())
	must(gz.Close())
	return buf.Bytes()
}

func pkg(constraint string) string {
	if constraint == "" {
		return "package m\n"
	}
	return "//go:build " + constraint + "\n\npackage m\n"
}

func TestFixtureTrees(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string // a substring of Darwin; "" means not darwin-specific
	}{
		{"pure Go", map[string]string{"a.go": pkg(""), "a_test.go": pkg(""), "README.md": "darwin"}, ""},
		{"_darwin.go", map[string]string{"a.go": pkg(""), "x_darwin.go": pkg("")}, "x_darwin.go is built for darwin/amd64 and not for"},
		{"_ios.go", map[string]string{"x_ios.go": pkg("")}, "x_ios.go is built for ios/"},
		{"_darwin_arm64.go", map[string]string{"x_darwin_arm64.go": pkg("")}, "darwin/arm64"},
		{"go:build unix", map[string]string{"sys.go": pkg("unix")}, "sys.go is built for darwin"},
		{"_unix.go with its constraint", map[string]string{"sys_unix.go": pkg("unix")}, "sys_unix.go"},
		{"not windows", map[string]string{"p/sys.go": pkg("!windows")}, "p/sys.go is built for darwin/amd64 and not for windows/amd64"},
		{"_linux.go only", map[string]string{"a.go": pkg(""), "x_linux.go": pkg(""), "y.go": pkg("linux")}, ""},
		{"not darwin", map[string]string{"a.go": pkg("!darwin")}, ""},
		{"_windows.go and !unix", map[string]string{"x_windows.go": pkg(""), "y.go": pkg("!unix")}, ""},
		{"an arch only", map[string]string{"x_amd64.go": pkg(""), "y.go": pkg("arm64")}, ""},
		{"never built", map[string]string{"gen.go": pkg("ignore")}, ""},
		{"a custom tag alone", map[string]string{"a.go": pkg("integration")}, ""},
		{"a custom tag with darwin", map[string]string{"a.go": pkg("darwin && integration")}, "a.go is built for darwin"},
		{"a custom tag or darwin", map[string]string{"a.go": pkg("(!slow && !go1.21) || darwin")}, "a.go is built for darwin"},
		{"cgo only", map[string]string{"a.go": pkg("cgo && unix")}, "a.go is built for darwin"},
		{"no cgo", map[string]string{"a.go": pkg("!cgo && !linux")}, "a.go is built for darwin"},
		{"#cgo darwin", map[string]string{"c.go": "package m\n\n/*\n#cgo darwin LDFLAGS: -framework IOKit\n*/\nimport \"C\"\n"}, "c.go has a `#cgo darwin` directive"},
		{"#cgo ios in a group", map[string]string{"c.go": "package m\n\nimport (\n\t// #cgo linux,amd64 ios CFLAGS: -DX\n\t\"C\"\n)\n"}, "`#cgo ios`"},
		{"#cgo linux", map[string]string{"c.go": "package m\n\n// #cgo linux LDFLAGS: -ldarwin\n// #cgo !darwin CFLAGS: -Ddarwin\nimport \"C\"\n"}, ""},
		{"darwin outside the preamble", map[string]string{"c.go": "package m\n\n// #cgo darwin CFLAGS: -DX\nvar x = 1\n",
			"d.go": "package m\n\nimport \"C\"\n\nvar s = `\n#cgo darwin CFLAGS: -DX`\n",
			"e.go": "package m\n\n// #cgo darwin CFLAGS: -DX\nimport \"os\"\n"}, ""},
		{"unreadable constraint", map[string]string{"a.go": "//go:build (\n\npackage m\n"}, "cannot be read"},
		{"does not parse and imports C", map[string]string{"a.go": "package m\n\nimport \"C\"\nimport (\n"}, "imports C and does not parse"},
		{"does not parse", map[string]string{"a.go": "package m\n\nimport (\n"}, ""},
		{"nested module ignored", map[string]string{"a.go": pkg(""), "sub/go.mod": goMod, "sub/x_darwin.go": pkg(""), "sub/deep/y_darwin.go": pkg("")}, ""},
		{"beside a nested module", map[string]string{"sub/go.mod": goMod, "subx/x_darwin.go": pkg("")}, "subx/x_darwin.go"},
		{"ignored directories", map[string]string{"vendor/v/x_darwin.go": pkg(""), "p/testdata/x_darwin.go": pkg(""),
			"_old/x_darwin.go": pkg(""), ".gen/x_darwin.go": pkg(""), "p/_x_darwin.go": pkg("")}, ""},
		{"the first in path order", map[string]string{"b_darwin.go": pkg(""), "a_darwin.go": pkg("")}, "a_darwin.go"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.files["go.mod"] = goMod
			v, err := repo{files: c.files}.judge(t)
			if err != nil {
				t.Fatal(err)
			}
			if !v.Module {
				t.Fatal("not seen as a module")
			}
			if (c.want == "") != (v.Darwin == "") || !strings.Contains(v.Darwin, c.want) {
				t.Fatalf("Darwin = %q, want %q", v.Darwin, c.want)
			}
		})
	}
}

func TestNoModuleAtTheRootIsNotJudged(t *testing.T) {
	// The archive must not even be asked for.
	v, err := repo{files: map[string]string{"x_darwin.go": pkg(""), "sub/go.mod": goMod}, status: http.StatusTeapot}.judge(t)
	if err != nil || v != (Verdict{}) {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestASymlinkCannotBeJudged(t *testing.T) {
	v, err := repo{files: map[string]string{"go.mod": goMod, "a.go": "x_darwin.go"}, modes: map[string]string{"a.go": "120000"}}.judge(t)
	if err != nil || !strings.Contains(v.Darwin, "symbolic link") {
		t.Fatalf("%+v %v", v, err)
	}
}

// Everything that leaves a file unread is an error, never "portable".
func TestUnreadIsAnError(t *testing.T) {
	ok := map[string]string{"go.mod": goMod, "a.go": pkg("")}
	whole := archive(t, ok)
	cases := []struct {
		name string
		f    repo
		want string
	}{
		{"the tree", repo{files: ok, treeErr: errors.New("boom")}, "reading the tree"},
		{"truncated", repo{files: ok, truncated: true}, "truncated"},
		{"no file at all", repo{files: map[string]string{}}, "no file at all"},
		{"the archive is refused", repo{files: ok, status: 403}, "403"},
		{"not gzip", repo{files: ok, raw: []byte("<html>")}, "reading the archive"},
		{"cut short", repo{files: ok, raw: whole[:len(whole)/2]}, "archive"},
		{"left out of the archive", repo{files: ok, archive: map[string]string{"go.mod": goMod}}, "does not hold 1 source file"},
		{"rewritten in the archive", repo{files: ok, archive: map[string]string{"a.go": "package other\n"}}, "is not the file in the tree"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v, err := c.f.judge(t)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%+v %v, want an error holding %q", v, err, c.want)
			}
		})
	}
}

// The archive's address may be impossible to ask, or nobody may answer it.
func TestAnArchiveThatCannotBeAskedFor(t *testing.T) {
	get := func(_ string, into any) error {
		return json.Unmarshal([]byte(`{"tree":[{"path":"go.mod","type":"blob"}]}`), into)
	}
	for api, want := range map[string]string{
		"http://\x7f":  "invalid control character",
		"nowhere://gh": "downloading the archive of abc",
	} {
		v, err := judged(t, get, api)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v %v, want an error holding %q", api, v, err, want)
		}
	}
}

// A file the archive stops in the middle of is reported as unreadable, not as a
// file that differs from the tree.
func TestAFileCutShortInTheArchive(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "o-r-abc/a.go", Typeflag: tar.TypeReg, Mode: 0o644, Size: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, "package m\n"); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	v, err := repo{files: map[string]string{"go.mod": goMod, "a.go": pkg("")}, raw: buf.Bytes()}.judge(t)
	if err == nil || !strings.Contains(err.Error(), "reading a.go from the archive") {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestBounds(t *testing.T) {
	files := map[string]string{"go.mod": goMod, "a.go": pkg("")}
	src, arch := maxSource, maxArchive
	t.Cleanup(func() { maxSource, maxArchive = src, arch })
	maxSource = int64(len(files["a.go"]))
	if _, err := (repo{files: files}).judge(t); err != nil {
		t.Fatalf("a file of exactly the bound: %v", err)
	}
	maxSource--
	if _, err := (repo{files: files}).judge(t); err == nil || !strings.Contains(err.Error(), "more than the") {
		t.Fatalf("an oversized file: %v", err)
	}
	maxSource, maxArchive = src, 700
	if _, err := (repo{files: files}).judge(t); err == nil {
		t.Fatal("an archive over the bound was read")
	}
}

func TestIsMacOSAndNotAcquired(t *testing.T) {
	for labels, want := range map[string]bool{"macos-latest": true, "macOS": true, "macos-26-intel": true, "ubuntu-latest": false, "self-hosted": false} {
		if got := IsMacOS([]string{labels}); got != want {
			t.Errorf("IsMacOS(%s) = %v", labels, got)
		}
	}
	na := waiver.Job{Status: "completed", Conclusion: "cancelled", Labels: []string{"macos-latest"}}
	if !NotAcquiredMacOS(na) {
		t.Error("a macOS job no runner acquired is not seen")
	}
	runner := int64(7)
	for name, edit := range map[string]func(*waiver.Job){
		"running":    func(j *waiver.Job) { j.Status, j.Conclusion = "queued", "" },
		"succeeded":  func(j *waiver.Job) { j.Conclusion = "success" },
		"timed out":  func(j *waiver.Job) { j.Conclusion = "timed_out" },
		"had runner": func(j *waiver.Job) { j.RunnerID = &runner },
		"had a step": func(j *waiver.Job) { j.Steps = []waiver.Step{{}} },
		"linux":      func(j *waiver.Job) { j.Labels = []string{"ubuntu-latest"} },
	} {
		j := na
		edit(&j)
		if NotAcquiredMacOS(j) {
			t.Errorf("%s: excusable", name)
		}
	}
}

func TestMacOSJob(t *testing.T) {
	var asked []string
	get := func(u string, into any) error {
		id := u[strings.LastIndex(u, "/")+1:]
		asked = append(asked, id)
		labels := map[string]string{"1": "ubuntu-latest", "2": "macos-15", "3": "macos-latest"}[id]
		if labels == "" {
			return fmt.Errorf("404 for %s", id)
		}
		b, _ := json.Marshal(map[string]any{"id": 1, "labels": []string{labels}})
		return json.Unmarshal(b, into)
	}
	// The name orders the questions; the labels answer them.
	name, err := MacOSJob(get, "", "o/r", []Check{{ID: 1, Name: "linux"}, {ID: 2, Name: "test (macOS)"}})
	if name != "test (macOS)" || err != nil || !slices.Equal(asked, []string{"2"}) {
		t.Fatalf("%q %v %v", name, err, asked)
	}
	if name, _ := MacOSJob(get, "", "o/r", []Check{{ID: 9, Name: "bot"}, {ID: 3, Name: "arm"}}); name != "arm" {
		t.Fatalf("a macOS job after an unreadable check: %q", name)
	}
	name, err = MacOSJob(get, "", "o/r", []Check{{ID: 1, Name: "darwin cross-build"}, {ID: 9, Name: "bot"}})
	if name != "" || err == nil {
		t.Fatalf("%q %v", name, err)
	}
	if name, err = MacOSJob(get, "", "o/r", nil); name != "" || err != nil {
		t.Fatalf("%q %v", name, err)
	}
}
