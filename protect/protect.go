// Package protect answers one question: does this push write the branch a
// repository's pull requests are supposed to land on?
//
// It is a package rather than a function in one command because two things ask
// it -- the wrapper, so the refusal is quick and legible, and the global hook,
// so it is refused whoever runs git and whatever they run it with. The hook is
// the floor; the wrapper is the manners.
package protect

import (
	"bufio"
	"io"
	"strings"
)

// Names are the branch names protected wherever a repository does not say
// otherwise. A repository whose default branch is something else is covered by
// the remote's own HEAD, which [Refs] takes as well.
var Names = []string{"main", "master"}

// isZeroID reports whether id is the all-zero object name git writes for a ref
// that does not exist yet, or that is being deleted: 40 digits in a SHA-1
// repository, 64 in a SHA-256 one.
func isZeroID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	return strings.Trim(id, "0") == ""
}

// isObjectID reports whether id is an object name as git writes it to a
// pre-push hook: 40 (SHA-1) or 64 (SHA-256) lowercase hex digits.
func isObjectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isRefName reports whether ref could be a ref name git writes to a pre-push
// hook: not empty, and without the bytes git-check-ref-format forbids anywhere
// in a name, the ASCII control characters (below 0x20 and 0x7f) and the space.
// Bytes above 0x7f are allowed: a branch may be named in UTF-8.
func isRefName(ref string) bool {
	if ref == "" {
		return false
	}
	for i := 0; i < len(ref); i++ {
		if c := ref[i]; c <= ' ' || c == 0x7f {
			return false
		}
	}
	return true
}

// Update is one line of what git feeds a pre-push hook on stdin.
type Update struct {
	LocalRef  string
	LocalSHA  string
	RemoteRef string
	RemoteSHA string
}

// Creating reports whether this update makes a ref that is not there yet.
//
// It is allowed even for a protected name: a repository whose main does not
// exist has nothing to open a pull request against, which is the shape of every
// first push to a new repository.
func (u Update) Creating() bool { return isZeroID(u.RemoteSHA) }

// Deleting reports whether this update removes a ref.
//
// A deletion publishes no content, so anything that judges what a push CONTAINS
// has nothing to look at and must not try: there is no local commit to read.
func (u Update) Deleting() bool { return isZeroID(u.LocalSHA) }

// Parse reads the ref updates git writes to a pre-push hook's stdin, and skips
// what it cannot read: see [ParseAll] for a caller that must not.
//
// A hook that refused a push because it misread a line would be worse than no
// hook, so a line that is not understood is dropped here rather than guessed at.
func Parse(r io.Reader) []Update {
	ups, _ := ParseAll(r)
	return ups
}

// ParseAll reads the lines "<local ref> <local sha> <remote ref> <remote sha>"
// git writes to a pre-push hook, and reports whether every non-blank line was
// understood.
//
// The line is read from the right: the last three fields hold no space, while
// the local ref may (git push origin "HEAD@{0 seconds ago}:refs/heads/x" writes
// six fields), and a parser that counted fields from the left skipped that push
// without a word. The fields are split on a single space, as git writes them:
// splitting on any Unicode space would shift them. Both object names must be
// what git writes (40 or 64 lowercase hex digits): a line whose remote ref ends
// in a tab or another space-like byte would otherwise be read one field off,
// with a commit id as the remote ref, and hand words of its own to git as a
// commit. The remote ref must hold no control character or space, which git
// never writes in a ref name: "refs/heads/main\t<id>" is not a branch other than
// main. A judge that must not let an unread line through refuses when ok is
// false.
func ParseAll(r io.Reader) (ups []Update, ok bool) {
	ok = true
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for s.Scan() {
		line := s.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, " ")
		n := len(f)
		if n < 4 || !isRefName(f[n-2]) || !isObjectID(f[n-1]) || !isObjectID(f[n-3]) {
			ok = false
			continue
		}
		ups = append(ups, Update{LocalRef: strings.Join(f[:n-3], " "), LocalSHA: f[n-3], RemoteSHA: f[n-1], RemoteRef: f[n-2]})
	}
	if s.Err() != nil {
		ok = false
	}
	return ups, ok
}

// Branch returns the branch a ref names, or "" when it is not a branch.
//
// TAGS ARE NOT BRANCHES, and this is the line that says so: a release tag is
// pushed to a repository whose default branch is protected, all day long, and a
// guard that refused those would be turned off within the hour.
func Branch(ref string) string {
	const prefix = "refs/heads/"
	if !strings.HasPrefix(ref, prefix) {
		return ""
	}
	return strings.TrimPrefix(ref, prefix)
}

// Protected reports whether name is a branch this refuses to write, given the
// remote's own default branch (which may be empty when it is not known).
func Protected(name, remoteDefault string) bool {
	// An empty name is never protected, not even when the remote default is
	// unknown (empty too): the name test is the only home of that rule.
	if name == "" {
		return false
	}
	if name == remoteDefault {
		return true
	}
	for _, n := range Names {
		if name == n {
			return true
		}
	}
	return false
}

// Blocked returns the protected branches an update list would write, in the
// order they appear, ignoring creations and everything that is not a branch.
func Blocked(ups []Update, remoteDefault string) []string {
	var out []string
	for _, u := range ups {
		b := Branch(u.RemoteRef)
		if !Protected(b, remoteDefault) || u.Creating() {
			continue
		}
		out = append(out, b)
	}
	return out
}
