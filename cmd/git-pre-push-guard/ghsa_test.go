package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// synthID builds an id at test time, so no source file carries one.
func synthID(a string) string {
	return "GHSA" + "-" + a + "-" + "2345" + "-" + "cfgh"
}

func init() {
	// the alphabet excludes vowels and some letters: a mistyped fixture would
	// make every test below pass for the wrong reason.
	if !ghsaPattern.MatchString(synthID("mpqr")) {
		panic("synthID does not match the pattern")
	}
}

type fakeAPI struct {
	repo, advisory, global int // statuses
	repoBody, advBody      string
	globalBody             string // %ID%: the id asked for
	err                    error
	calls                  int
	paths                  []string
}

func (f *fakeAPI) get(path string) (int, http.Header, []byte, error) {
	f.calls++
	f.paths = append(f.paths, path)
	if f.err != nil {
		return 0, nil, nil, f.err
	}
	switch {
	case strings.Contains(path, "/security-advisories/"):
		// %ID% in a fixture is the id asked for, as GitHub's answer names it
		_, id, _ := strings.Cut(path, "/security-advisories/")
		b := strings.ReplaceAll(f.advBody, "%ID%", id)
		return f.advisory, nil, []byte(strings.ReplaceAll(b, "%UPID%", strings.ToUpper(id))), nil
	case strings.HasPrefix(path, "/advisories/"):
		id := strings.TrimPrefix(path, "/advisories/")
		return f.global, nil, []byte(strings.ReplaceAll(f.globalBody, "%ID%", id)), nil
	default:
		return f.repo, nil, []byte(f.repoBody), nil
	}
}

// pushOne makes a repository whose one commit has message msg and adds a file
// holding body, and returns the refs line git would send.
func pushOne(t *testing.T, msg, body string) []byte {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "root")
	if err := os.WriteFile(dir+"/f.txt", []byte("a\n"+body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "f.txt")
	run("-c", "commit.gpgsign=false", "commit", "-q", "-m", msg)
	sha := run("rev-parse", "HEAD")
	return []byte("refs/heads/main " + sha + " refs/heads/main " + zero40 + "\n")
}

func judge(t *testing.T, f *fakeAPI, url string, refs []byte) (int, string) {
	t.Helper()
	old := ghsaAPI
	ghsaAPI = f.get
	t.Cleanup(func() { ghsaAPI = old })
	var errb bytes.Buffer
	code := judgeGHSA([]string{"origin", url}, refs, &errb)
	return code, errb.String()
}

const pubURL = "https://github.com/o/r.git"

func TestNoIdMeansNoAPICall(t *testing.T) {
	refs := pushOne(t, "plain message", "plain body")
	f := &fakeAPI{err: errors.New("must not be called")}
	if code, out := judge(t, f, pubURL, refs); code != 0 || f.calls != 0 {
		t.Fatalf("code %d calls %d: %s", code, f.calls, out)
	}
}

func TestADraftIsRefusedAndTheIdIsNeverPrinted(t *testing.T) {
	id := synthID("mpqr")
	refs := pushOne(t, "fix\n\nrefs "+strings.ToLower(id), "x")
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: `{"state":"draft","published_at":null}`, global: 404}
	code, out := judge(t, f, pubURL, refs)
	if code != 1 || !strings.Contains(out, "message line 3") || !strings.Contains(out, string(refs[len("refs/heads/main "):len("refs/heads/main ")+40])) {
		t.Fatalf("code %d: %s", code, out)
	}
	if strings.Contains(strings.ToLower(out), strings.ToLower(id)) || strings.Contains(out, "cfgh") {
		t.Fatalf("the id was printed: %s", out)
	}
}

func TestAnIdInAnAddedDiffLineIsFound(t *testing.T) {
	id := synthID("mpqr")
	refs := pushOne(t, "doc", "see "+id)
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 404}
	code, out := judge(t, f, pubURL, refs)
	if code != 1 || !strings.Contains(out, "diff line") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestAPublishedAdvisoryPasses(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	for name, f := range map[string]*fakeAPI{
		"repo advisory state": {repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: pubBody},
		"published_at set":    {repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: `{"ghsa_id":"%ID%","state":"closed","published_at":"2026-01-01T00:00:00Z"}`},
		"id in other case":    {repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: `{"ghsa_id":"%UPID%","state":"published","published_at":"2026-01-01T00:00:00Z"}`},
		"global database":     {repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 200, globalBody: globalPubBody},
		"global, other case":  {repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 200, globalBody: `{"ghsa_id":"` + strings.ToUpper(synthID("mpqr")) + `","type":"reviewed","published_at":"2026-01-01T00:00:00Z","withdrawn_at":null}`},
		"global, withdrawn":   {repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 200, globalBody: `{"ghsa_id":"%ID%","type":"reviewed","published_at":"2026-01-01T00:00:00Z","withdrawn_at":"2026-02-01T00:00:00Z"}`},
	} {
		if code, out := judge(t, f, pubURL, refs); code != 0 {
			t.Errorf("%s: code %d: %s", name, code, out)
		}
	}
}

// globalPubBody is the global database's answer for a published advisory, with
// the fields its schema requires (GitHub REST "Global security advisories").
const globalPubBody = `{"ghsa_id":"%ID%","type":"reviewed","published_at":"2026-01-01T00:00:00Z","withdrawn_at":null}`

// A 200 from the global database is evidence only when its body names the id
// asked for and carries a published_at; any other 200 is unread and refused,
// and no sibling listing is consulted (only a clean 404 leaves room for one).
func TestAGlobalAnswerThatProvesNothingIsRefused(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	other := synthID("vwxc")
	for name, body := range map[string]string{
		"empty body":           ``,
		"not json":             `not json`,
		"empty object":         `{}`,
		"a list":               `[` + globalPubBody + `]`,
		"another id":           `{"ghsa_id":"` + other + `","published_at":"2026-01-01T00:00:00Z","withdrawn_at":null}`,
		"empty id":             `{"ghsa_id":"","published_at":"2026-01-01T00:00:00Z","withdrawn_at":null}`,
		"no published_at":      `{"ghsa_id":"%ID%","withdrawn_at":null}`,
		"null published_at":    `{"ghsa_id":"%ID%","published_at":null,"withdrawn_at":null}`,
		"blank published_at":   `{"ghsa_id":"%ID%","published_at":"   ","withdrawn_at":null}`,
		"not a date":           `{"ghsa_id":"%ID%","published_at":"yes","withdrawn_at":null}`,
		"published_at numeric": `{"ghsa_id":"%ID%","published_at":1,"withdrawn_at":null}`,
	} {
		f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 200, globalBody: body}
		code, out := judge(t, f, pubURL, refs)
		if code != 1 {
			t.Errorf("%s: passed (code %d): %s", name, code, out)
		}
		for _, p := range f.paths {
			if strings.HasPrefix(p, "/orgs/") {
				t.Errorf("%s: a 200 from the global database fell through to the organisation listing (%s)", name, p)
			}
		}
	}
}

// pubBody is the answer for a published advisory: it names the id asked for
// (%ID%, filled in by fakeAPI) and has a published_at.
const pubBody = `{"ghsa_id":"%ID%","state":"published","published_at":"2026-01-01T00:00:00Z"}`

// The pushed repository's own answer is evidence only when it names the id
// asked for and carries a published_at; the global database then answers 404.
func TestAnAnswerWithoutPublishedAtOrOfAnotherIdIsRefused(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	other := synthID("vwxc")
	for name, body := range map[string]string{
		"state published, no published_at":   `{"ghsa_id":"%ID%","state":"published"}`,
		"state published, null published_at": `{"ghsa_id":"%ID%","state":"published","published_at":null}`,
		"state published, empty":             `{"ghsa_id":"%ID%","state":"published","published_at":""}`,
		"state published, blank":             `{"ghsa_id":"%ID%","state":"published","published_at":" "}`,
		"another id":                         `{"ghsa_id":"` + other + `","state":"published","published_at":"2026-01-01T00:00:00Z"}`,
		"no id":                              `{"state":"published","published_at":"2026-01-01T00:00:00Z"}`,
		"empty id":                           `{"ghsa_id":"","state":"published","published_at":"2026-01-01T00:00:00Z"}`,
	} {
		f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: body, global: 404}
		if code, out := judge(t, f, pubURL, refs); code != 1 {
			t.Errorf("%s: passed (code %d): %s", name, code, out)
		}
	}
}

func TestAnUnreadableAdvisoryIsRefused(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	for _, st := range []int{404, 403, 401, 500} {
		f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: st, global: st}
		if code, out := judge(t, f, pubURL, refs); code != 1 {
			t.Errorf("status %d: code %d: %s", st, code, out)
		}
	}
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 200, advBody: "not json", global: 404}
	if code, _ := judge(t, f, pubURL, refs); code != 1 {
		t.Errorf("garbled body passed")
	}
}

func TestAPrivateRepositoryIsAllowed(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	for _, body := range []string{`{"private":true}`, `{"visibility":"private"}`, `{"visibility":"internal"}`} {
		f := &fakeAPI{repo: 200, repoBody: body, advisory: 404, global: 404}
		if code, out := judge(t, f, pubURL, refs); code != 0 {
			t.Errorf("%s: code %d: %s", body, code, out)
		}
	}
}

func TestAnUnreadableVisibilityIsRefusedFailClosed(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	for name, f := range map[string]*fakeAPI{
		"403":      {repo: 403, advisory: 200, advBody: pubBody},
		"404":      {repo: 404, global: 200},
		"error":    {err: errors.New("down")},
		"no field": {repo: 200, repoBody: `{}`, global: 200},
	} {
		if code, out := judge(t, f, pubURL, refs); code != 1 || !strings.Contains(out, "visibility") {
			t.Errorf("%s: code %d: %s", name, code, out)
		}
	}
}

func TestTheEscapeAndNonGitHubRemotesAreLeftAlone(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	f := &fakeAPI{err: errors.New("must not be called")}
	if code, _ := judge(t, f, "https://gitlab.com/o/r.git", refs); code != 0 || f.calls != 0 {
		t.Fatalf("a non-GitHub remote was judged")
	}
	t.Setenv(ghsaEscape, "1")
	if code, _ := judge(t, f, pubURL, refs); code != 0 || f.calls != 0 {
		t.Fatalf("the escape was ignored")
	}
}

func TestGithubRepo(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/r.git":           "o/r",
		"https://github.com/o/r":               "o/r",
		"git@github.com:o/r.git":               "o/r",
		"ssh://git@github.com/o/r.git":         "o/r",
		"https://gitlab.com/o/r.git":           "",
		"git@github.com:o/r/extra.git":         "",
		"https://github.com/o":                 "",
		"git@gitlab.com:o/r.git":               "",
		"/local/path":                          "",
		"https://github.com.evil.io/o/r":       "",
		"ssh://git@ssh.github.com:443/o/r.git": "o/r",
		"https://www.github.com/o/r":           "o/r",
		"https://github.com./o/r":              "o/r",
		"git@github.com-work:o/r.git":          "o/r",
		"https://github.com/o/r%3Fa=b":         "",
		"git@[github.com]:o/r.git":             "o/r",
		"https://github.com/../r":              "",
		"https://github.com/o/..":              "",
	} {
		o, r, ok := githubRepo(in)
		got := ""
		if ok {
			got = o + "/" + r
		}
		if got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestTheRealAPIReadsTheTokenFileAndSendsItAsABearer(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization") + " " + r.URL.Path
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tok, []byte("sekret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldBase, oldTok := ghsaBase, ghsaTokenPath
	t.Cleanup(func() { ghsaBase, ghsaTokenPath = oldBase, oldTok })
	ghsaBase, ghsaTokenPath = srv.URL, func() string { return tok }

	st, _, _, err := realGHSAAPI("/x")
	if err != nil || st != http.StatusTeapot || got != "Bearer sekret /x" {
		t.Fatalf("st %d err %v got %q", st, err, got)
	}

	ghsaTokenPath = func() string { return tok + ".missing" }
	if _, _, _, err := realGHSAAPI("/x"); err == nil || strings.Contains(err.Error(), "sekret") {
		t.Fatalf("a missing token must be an error: %v", err)
	}

	ghsaTokenPath = func() string { return tok }
	ghsaBase = "://bad"
	if _, _, _, err := realGHSAAPI("/x"); err == nil {
		t.Fatal("a malformed URL must be an error")
	}

	ghsaBase = srv.URL
	srv.Close()
	if _, _, _, err := realGHSAAPI("/x"); err == nil {
		t.Fatal("a dead server must be an error")
	}
}

func TestAVisibilityBodyIsIgnoredWithoutA200(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	f := &fakeAPI{repo: 403, repoBody: `{"private":true}`, global: 200}
	if code, _ := judge(t, f, pubURL, refs); code != 1 {
		t.Fatal("a private-looking body under a 403 passed")
	}
}

func TestRunRefusesAnUnpublishedIdBeforeChaining(t *testing.T) {
	refs := pushOne(t, "fix "+synthID("mpqr"), "x")
	f := &fakeAPI{repo: 200, repoBody: `{"private":false}`, advisory: 404, global: 404}
	oldAPI, oldBudget := ghsaAPI, judgeBudget
	ghsaAPI = f.get
	judgeBudget = func([]string, []byte, io.Writer, io.Writer) int { return 0 }
	t.Cleanup(func() { ghsaAPI, judgeBudget = oldAPI, oldBudget })
	var out, errb bytes.Buffer
	if code := run([]string{"origin", pubURL}, bytes.NewReader(refs), &out, &errb); code != 1 || !strings.Contains(errb.String(), "security advisory") {
		t.Fatalf("code %d: %s", code, errb.String())
	}
}
