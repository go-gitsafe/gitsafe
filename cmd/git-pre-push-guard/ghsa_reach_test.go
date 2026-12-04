package main

import (
	"os"
	"strings"
	"testing"
)

func TestWhatARefReachesIsScanned(t *testing.T) {
	id := synthID("mpqr")
	noTag := []string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	cases := map[string]func(t *testing.T) []byte{
		"a tag of a tag": func(t *testing.T) []byte {
			run := repoT(t)
			run(append(noTag, "tag", "-a", "inner", "-m", "fix "+id)...)
			inner := run("rev-parse", "inner")
			run(append(noTag, "tag", "-a", "outer", "-m", "clean", inner)...)
			return refsFor("refs/tags/outer", run("rev-parse", "outer"), zero40)
		},
		"a ref to a blob": func(t *testing.T) []byte {
			run := repoT(t)
			if err := os.WriteFile("b.txt", []byte("x "+id+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return refsFor("refs/tags/b", run("hash-object", "-w", "b.txt"), zero40)
		},
		"a tag of a blob": func(t *testing.T) []byte {
			run := repoT(t)
			if err := os.WriteFile("b.txt", []byte("x "+id+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			blob := run("hash-object", "-w", "b.txt")
			run(append(noTag, "tag", "-a", "tb", "-m", "clean", blob)...)
			return refsFor("refs/tags/tb", run("rev-parse", "tb"), zero40)
		},
		"a ref to a tree path": func(t *testing.T) []byte {
			run := repoT(t)
			commitFile(t, run, id+".md", "x\n", "doc")
			return refsFor("refs/tags/t", run("rev-parse", "HEAD^{tree}"), zero40)
		},
		"a ref to a tree blob": func(t *testing.T) []byte {
			run := repoT(t)
			commitFile(t, run, "a.txt", "x "+id+"\n", "doc")
			return refsFor("refs/tags/t", run("rev-parse", "HEAD^{tree}"), zero40)
		},
		"an author name": func(t *testing.T) []byte {
			run := repoT(t)
			run("-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "--author", id+" <a@b.c>", "-m", "x")
			return refsFor("refs/heads/main", run("rev-parse", "HEAD"), zero40)
		},
		"a message git re-encodes": func(t *testing.T) []byte {
			run := repoT(t)
			run("-c", "commit.gpgsign=false", "-c", "i18n.commitEncoding=UTF-16LE", "commit", "-q", "--allow-empty", "-m", "fix "+id)
			return refsFor("refs/heads/main", run("rev-parse", "HEAD"), zero40)
		},
		"a message with a NUL before the id": func(t *testing.T) []byte {
			run := repoT(t)
			if err := os.WriteFile("raw.commit", []byte("tree "+run("rev-parse", "HEAD^{tree}")+"\nauthor t <t@e.c> 0 +0000\ncommitter t <t@e.c> 0 +0000\n\nclean\x00\nfix "+id+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return refsFor("refs/heads/main", run("hash-object", "-t", "commit", "-w", "--literally", "raw.commit"), zero40)
		},
		"a UTF-16 file": func(t *testing.T) []byte {
			run := repoT(t)
			var b strings.Builder
			for _, c := range id {
				b.WriteRune(c)
				b.WriteByte(0)
			}
			return refsFor("refs/heads/main", commitFile(t, run, "u.txt", "\xff\xfe"+b.String(), "u"), zero40)
		},
		"a commit in the first commit of a new history": func(t *testing.T) []byte {
			run := repoT(t)
			run("checkout", "-q", "--orphan", "o")
			return refsFor("refs/heads/o", commitFile(t, run, "a.txt", "x "+id+"\n", "root2"), zero40)
		},
		"a change only a merge makes": func(t *testing.T) []byte {
			run := repoT(t)
			base := run("rev-parse", "HEAD")
			run("checkout", "-q", "--detach", base)
			side := commitFile(t, run, "side.txt", "s\n", "side")
			run("checkout", "-q", "--detach", base)
			commitFile(t, run, "main.txt", "m\n", "mainline")
			run("-c", "commit.gpgsign=false", "merge", "-q", "--no-ff", "--no-commit", side)
			if err := os.WriteFile("evil.txt", []byte("x "+id+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			run("add", "-A")
			run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "merge")
			return refsFor("refs/heads/main", run("rev-parse", "HEAD"), zero40)
		},
		"a commit hidden by a replace ref": func(t *testing.T) []byte {
			run := repoT(t)
			base := run("rev-parse", "HEAD")
			evil := commitFile(t, run, "a.txt", "x\n", "fix "+id)
			run("checkout", "-q", "--detach", base)
			clean := commitFile(t, run, "a.txt", "x\n", "clean")
			run("replace", evil, clean)
			return refsFor("refs/heads/main", evil, zero40)
		},
		"a commit known only from another remote": func(t *testing.T) []byte {
			run := repoT(t)
			sha := commitFile(t, run, "a.txt", "x\n", "fix "+id)
			run("update-ref", "refs/remotes/advisory-fork/main", sha)
			return refsFor("refs/heads/main", sha, zero40)
		},
	}
	for name, mk := range cases {
		refs := mk(t)
		if code, out := judge(t, draftAPI(), pubURL, refs); code != 1 {
			t.Errorf("%s: code %d: %s", name, code, out)
		} else if strings.Contains(strings.ToLower(out), strings.ToLower(id)) {
			t.Errorf("%s: the id was printed", name)
		}
	}
}

func TestAnUnknownRemoteTipIsRetriedWithoutIt(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	code, out := judge(t, draftAPI(), pubURL, refsFor("refs/heads/main", sha, strings.Repeat("a", 40)))
	if code != 1 || strings.Contains(out, "git could not") || !strings.Contains(out, "message line 1") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestAGitFailureRefusesEvenWithAPublishedIdAndNamesNoRemote(t *testing.T) {
	run := repoT(t)
	id := synthID("mpqr")
	root := run("rev-parse", "HEAD")
	run("checkout", "-q", "--detach", root)
	side := commitFile(t, run, "s.txt", "x\n", "fix "+id)
	run("checkout", "-q", "--detach", root)
	commitFile(t, run, "a.txt", "x\n", "one")
	bad := commitFile(t, run, "a.txt", "y\n", "two")
	parent := run("rev-parse", "HEAD~1")
	if err := os.Remove(".git/objects/" + parent[:2] + "/" + parent[2:]); err != nil {
		t.Fatal(err)
	}
	refs := append(refsFor("refs/heads/side", side, zero40), refsFor("refs/heads/main", bad, zero40)...)
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: `{"state":"published"}`}
	old := ghsaAPI
	ghsaAPI = f.get
	t.Cleanup(func() { ghsaAPI = old })
	var errb strings.Builder
	code := judgeGHSA([]string{"r" + strings.ToLower(id), pubURL}, refs, &errb)
	if code != 1 || !strings.Contains(errb.String(), "git could not") {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if strings.Contains(strings.ToLower(errb.String()), strings.ToLower(id)) {
		t.Fatalf("the remote name, which can carry an id, was printed: %s", errb.String())
	}
}

func TestAnUppercaseIdIsLookedUpInLowercase(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix GHSA-MPQR-2345-CFGH")
	f := draftAPI()
	judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40))
	if !strings.Contains(strings.Join(f.paths, " "), "/advisories/GHSA-mpqr-2345-cfgh") {
		t.Fatalf("paths %v", f.paths)
	}
}

func TestARepositoryAdvisoryThatIsNot200IsNotPublished(t *testing.T) {
	run := repoT(t)
	sha := commitFile(t, run, "a.txt", "x\n", "fix "+synthID("mpqr"))
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 403, advBody: `{"state":"published"}`, global: 404}
	if code, out := judge(t, f, pubURL, refsFor("refs/heads/main", sha, zero40)); code != 1 {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestDeletingARefIsNotScanned(t *testing.T) {
	repoT(t)
	f := &fakeAPI{err: os.ErrClosed}
	refs := []byte("(delete) " + zero40 + " refs/heads/gone " + strings.Repeat("c", 40) + "\n")
	if code, out := judge(t, f, pubURL, refs); code != 0 || f.calls != 0 {
		t.Fatalf("code %d calls %d: %s", code, f.calls, out)
	}
}

func TestAnUnreadableTagOrTreeRefuses(t *testing.T) {
	noTag := []string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}
	rawTag := func(t *testing.T, run func(...string) string, body string) string {
		if err := os.WriteFile("raw.tag", []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return run("hash-object", "-t", "tag", "-w", "--literally", "raw.tag")
	}
	cases := map[string]func(t *testing.T) []byte{
		"a chain of tags that is too long": func(t *testing.T) []byte {
			run := repoT(t)
			prev := run("rev-parse", "HEAD")
			for i := 0; i <= maxPeel; i++ {
				name := "t" + strings.Repeat("x", i)
				run(append(noTag, "tag", "-a", name, "-m", "clean", prev)...)
				prev = run("rev-parse", name)
			}
			return refsFor("refs/tags/top", prev, zero40)
		},
		"a tag with no object line": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/tags/x", rawTag(t, run, "garbage\n\nmsg\n"), zero40)
		},
		"a tag of an object that is not here": func(t *testing.T) []byte {
			run := repoT(t)
			return refsFor("refs/tags/x", rawTag(t, run, "object "+strings.Repeat("d", 40)+"\ntype commit\ntag x\ntagger t <t@e.c> 0 +0000\n\nmsg\n"), zero40)
		},
		"a tree with too many blobs": func(t *testing.T) []byte {
			run := repoT(t)
			for i := 0; i <= maxTreeBlobs; i++ {
				if err := os.WriteFile("f"+strings.Repeat("y", i%7)+string(rune('a'+i%26))+strings.Repeat("z", i/26), []byte("x\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			run("add", "-A")
			run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "many")
			return refsFor("refs/tags/t", run("rev-parse", "HEAD^{tree}"), zero40)
		},
		"a tree whose subtree is missing": func(t *testing.T) []byte {
			run := repoT(t)
			if err := os.Mkdir("d", 0o755); err != nil {
				t.Fatal(err)
			}
			commitFile(t, run, "d/x.txt", "x\n", "sub")
			sub := run("rev-parse", "HEAD:d")
			if err := os.Remove(".git/objects/" + sub[:2] + "/" + sub[2:]); err != nil {
				t.Fatal(err)
			}
			return refsFor("refs/tags/t", run("rev-parse", "HEAD^{tree}"), zero40)
		},
	}
	for name, mk := range cases {
		refs := mk(t)
		f := &fakeAPI{err: os.ErrClosed}
		if code, out := judge(t, f, pubURL, refs); code != 1 || !strings.Contains(out, "git could not") {
			t.Errorf("%s: code %d: %s", name, code, out)
		}
	}
}
