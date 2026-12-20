package protect

import (
	"strings"
	"testing"
)

func TestATagIsNotABranch(t *testing.T) {
	// The rule this exists to keep: a release tag goes to a repository whose
	// default branch is protected, all day long. A guard that refused those
	// would be switched off within the hour, and then it would be protecting
	// nothing at all.
	ups := Parse(strings.NewReader(
		"refs/tags/v1.2.3 aaaa refs/tags/v1.2.3 0000000000000000000000000000000000000000\n"))
	if got := Blocked(ups, "main"); len(got) != 0 {
		t.Errorf("a tag was blocked: %v", got)
	}
}

func TestWritingTheDefaultBranchIsBlocked(t *testing.T) {
	ups := Parse(strings.NewReader(
		"refs/heads/main aaaa refs/heads/main bbbb\n"))
	if got := Blocked(ups, "main"); len(got) != 1 || got[0] != "main" {
		t.Errorf("Blocked = %v, want [main]", got)
	}
	// master too, and a repository whose default is neither.
	for branch, def := range map[string]string{"master": "master", "trunk": "trunk"} {
		ups := Parse(strings.NewReader(
			"refs/heads/" + branch + " aaaa refs/heads/" + branch + " bbbb\n"))
		if got := Blocked(ups, def); len(got) != 1 {
			t.Errorf("%s: Blocked = %v, want it blocked", branch, got)
		}
	}
}

func TestAnOrdinaryBranchGoesThrough(t *testing.T) {
	ups := Parse(strings.NewReader(
		"refs/heads/a-fix aaaa refs/heads/a-fix bbbb\n"))
	if got := Blocked(ups, "main"); len(got) != 0 {
		t.Errorf("an ordinary branch was blocked: %v", got)
	}
}

func TestCreatingTheDefaultBranchIsAllowed(t *testing.T) {
	// A repository whose main does not exist has nothing to open a pull
	// request against. That is every first write to a new repository, and
	// refusing it would make this guard the thing that stops work.
	ups := Parse(strings.NewReader(
		"refs/heads/main aaaa refs/heads/main 0000000000000000000000000000000000000000\n"))
	if got := Blocked(ups, "main"); len(got) != 0 {
		t.Errorf("creating main was blocked: %v", got)
	}
}

func TestDeletingTheDefaultBranchIsBlocked(t *testing.T) {
	// Deleting is a write like any other, and a worse one.
	ups := Parse(strings.NewReader(
		"(delete) 0000000000000000000000000000000000000000 refs/heads/main bbbb\n"))
	if got := Blocked(ups, "main"); len(got) != 1 {
		t.Errorf("deleting main was not blocked: %v", got)
	}
}

func TestSeveralRefsAtOnce(t *testing.T) {
	// Everything at once, or a branch and the default branch in one command:
	// the protected one has to be found among the rest.
	ups := Parse(strings.NewReader(
		"refs/heads/a-fix aaaa refs/heads/a-fix bbbb\n" +
			"refs/heads/main cccc refs/heads/main dddd\n" +
			"refs/tags/v1.0.0 eeee refs/tags/v1.0.0 0000000000000000000000000000000000000000\n"))
	got := Blocked(ups, "main")
	if len(got) != 1 || got[0] != "main" {
		t.Errorf("Blocked = %v, want [main]", got)
	}
}

func TestALineThatIsNotFourFieldsIsSkipped(t *testing.T) {
	// A hook that refused because it misread a line would be worse than no
	// hook at all.
	ups := Parse(strings.NewReader("nonsense\n\nrefs/heads/main a b\n"))
	if len(ups) != 0 {
		t.Errorf("parsed %v from lines that are not ref updates", ups)
	}
}

func TestProtectedWithNoRemoteDefault(t *testing.T) {
	// A remote that will not say what its default branch is still gets main
	// and master defended, because those are what it is nearly always called.
	if !Protected("main", "") || !Protected("master", "") {
		t.Error("main and master are not protected without a remote default")
	}
	if Protected("a-fix", "") {
		t.Error("an ordinary branch is protected")
	}
	if Protected("", "main") {
		t.Error("the empty branch name is protected")
	}
}

// Deleting is the question judging a push's CONTENT has to ask first: a deletion
// has no local commit to read, so anything that reads one must skip it.
func TestDeletingIsNotCreating(t *testing.T) {
	const zero = "0000000000000000000000000000000000000000"
	ups := Parse(strings.NewReader(
		"(delete) " + zero + " refs/heads/gone bbbb\n" +
			"refs/heads/new aaaa refs/heads/new " + zero + "\n" +
			"refs/heads/ord aaaa refs/heads/ord bbbb\n"))
	if len(ups) != 3 {
		t.Fatalf("Parse gave %d updates, want 3", len(ups))
	}
	if !ups[0].Deleting() || ups[0].Creating() {
		t.Error("a deletion should read as deleting and not as creating")
	}
	if !ups[1].Creating() || ups[1].Deleting() {
		t.Error("a creation should read as creating and not as deleting")
	}
	if ups[2].Creating() || ups[2].Deleting() {
		t.Error("an ordinary update is neither")
	}
}

// A source expression with a space ("HEAD@{0 seconds ago}:refs/heads/main") makes
// git write more than four fields: the line is read from the right, and the
// protected branch is still found. Skipping it let that push past every check.
func TestARefWithASpaceStillReachesTheProtectedBranch(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	ups := Parse(strings.NewReader("HEAD@{0 seconds ago} " + sha + " refs/heads/main " + sha + "\n"))
	if got := Blocked(ups, ""); len(got) != 1 || got[0] != "main" {
		t.Fatalf("Blocked = %v from %v, want [main]", got, ups)
	}
	if ups[0].LocalRef != "HEAD@{0 seconds ago}" {
		t.Errorf("LocalRef = %q", ups[0].LocalRef)
	}
}

// ParseAll says when a line was not understood, so a caller can refuse it.
func TestParseAllReportsALineItCouldNotRead(t *testing.T) {
	if _, ok := ParseAll(strings.NewReader("refs/heads/a aaaa refs/heads/a bbbb\n\n")); !ok {
		t.Error("a good list, with a blank line, was reported unreadable")
	}
	for _, in := range []string{"nonsense\n", "refs/heads/main a b\n", "a b c  \n"} {
		if _, ok := ParseAll(strings.NewReader(in)); ok {
			t.Errorf("%q was reported readable", in)
		}
	}
}

// A SHA-256 repository writes an all-zero id of 64 digits.
func TestAZeroIdOfASHA256RepositoryIsAZeroId(t *testing.T) {
	zero := strings.Repeat("0", 64)
	one := strings.Repeat("1", 64)
	ups := Parse(strings.NewReader("refs/heads/n " + one + " refs/heads/n " + zero + "\n(delete) " + zero + " refs/heads/g " + one + "\n"))
	if len(ups) != 2 || !ups[0].Creating() || ups[0].Deleting() || !ups[1].Deleting() || ups[1].Creating() {
		t.Fatalf("updates = %+v", ups)
	}
}

// Only a 40- or 64-digit run of zeros is the zero id: an empty field, a short or
// a long run of zeros, is not, so it is neither a creation nor a deletion.
func TestOnlyAFullLengthRunOfZerosIsTheZeroId(t *testing.T) {
	for _, id := range []string{"", "0", strings.Repeat("0", 39), strings.Repeat("0", 41), strings.Repeat("0", 63), strings.Repeat("0", 65)} {
		u := Update{LocalSHA: id, RemoteSHA: id}
		if u.Creating() || u.Deleting() {
			t.Errorf("%d zeros were read as the zero id", len(id))
		}
	}
	for _, n := range []int{40, 64} {
		z := strings.Repeat("0", n)
		if u := (Update{LocalSHA: z, RemoteSHA: z}); !u.Creating() || !u.Deleting() {
			t.Errorf("%d zeros were not read as the zero id", n)
		}
	}
}

func TestBranchIsTheNameUnderRefsHeadsOnly(t *testing.T) {
	for ref, want := range map[string]string{
		"refs/heads/main":   "main",
		"refs/heads/a/b":    "a/b",
		"refs/tags/main":    "",
		"refs/remotes/main": "",
		"main":              "",
		"":                  "",
	} {
		if got := Branch(ref); got != want {
			t.Errorf("Branch(%q) = %q, want %q", ref, got, want)
		}
	}
	if Protected("", "") || Protected("", "main") {
		t.Error("an empty name was protected")
	}
}
