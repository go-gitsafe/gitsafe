package main

// The major line of a module whose tag prefix is shared with another major.
//
// Sources, opened before this was written:
//
//   - https://go.dev/ref/mod#major-version-suffixes : a module at major version 2
//     or higher has a path ending in /vN; v0 and v1 have no suffix.
//   - https://go.dev/ref/mod#vcs-version : the module subdirectory does not
//     include the major version suffix, so sub (v1 tags) and sub/v2 (v2 tags) both
//     tag as sub/vX.Y.Z; "the major version number of a semantic version tag must
//     be consistent with the module path's major version suffix".
//
// So which tags are a module's releases is decided by its own go.mod path: the
// nearest go.mod of the changed files, read at the pull request's head.

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/go-gitsafe/gitsafe/relver"
)

// pathLineMajor is the major line a module path declares: N for a /vN suffix
// (N >= 2), else 1 (the line of v0 and v1 tags).
func pathLineMajor(modPath string) uint64 {
	if i := strings.LastIndex(modPath, "/"); i >= 0 {
		if n, ok := majorDir(modPath[i+1:]); ok {
			return n
		}
	}
	return 1
}

// goModPath reads the module path of a go.mod: the first module directive.
func goModPath(src string) (string, bool) {
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "module")
		if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		if i := strings.Index(rest, "//"); i >= 0 {
			rest = rest[:i]
		}
		rest = strings.Trim(strings.TrimSpace(rest), "\"`")
		return rest, rest != ""
	}
	return "", false
}

// manyMajors says whether the stable tags under prefix span more than one major
// line (v0 and v1 are one line). Only then is the module path worth a read.
func manyMajors(tags []string, prefix string) bool {
	lines := map[uint64]bool{}
	for _, n := range relver.Line(tags, prefix) {
		if v, _, ok := relver.ParseCore(n); ok {
			if _, found := relver.Highest([]string{n}); found {
				lines[max(v[0], 1)] = true
			}
		}
	}
	return len(lines) > 1
}

// readModPaths reads the module path of every touched module whose prefix holds
// several major lines. A go.mod that cannot be read is an error: it refuses.
func readModPaths(token, repo, ref string, f releaseFacts) (map[string]string, error) {
	dirs := map[string]bool{}
	for _, file := range f.Triggers {
		if dir, ok := ownerOf(file, f.Modules); ok {
			if prefix, major := moduleLine(dir); major == 0 && manyMajors(f.Tags, prefix) {
				dirs[dir] = true
			}
		}
	}
	out := map[string]string{}
	for dir := range dirs {
		name := "go.mod"
		if dir != "" {
			name = dir + "/go.mod"
		}
		var c struct {
			Encoding string `json:"encoding"`
			Content  string `json:"content"`
		}
		if err := get(token, fmt.Sprintf("%s/repos/%s/contents/%s?ref=%s", apiBase, repo, name, ref), &c); err != nil {
			return nil, fmt.Errorf("reading %s of %s at %s: %w", name, repo, ref, err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(c.Content, "\n", ""))
		if err != nil || c.Encoding != "base64" {
			return nil, fmt.Errorf("%s of %s at %s is not readable (encoding %q)", name, repo, ref, c.Encoding)
		}
		p, ok := goModPath(string(raw))
		if !ok {
			return nil, fmt.Errorf("%s of %s at %s declares no module path", name, repo, ref)
		}
		out[dir] = p
	}
	return out, nil
}
