// git-pre-push-guard refuses any push to a URL that carries a credential.
//
// It is installed as a GLOBAL git hook, so it applies to every repository, every
// tool and every person or agent that runs git on this machine — not only to
// those that remembered to use the safe wrapper. Documentation asks; a hook
// refuses.
//
// It exists because a token was written into a push URL twice and git echoed it
// back both times. The wrapper that prevents that is only used by whoever knows
// to use it; this is the floor underneath.
//
// git invokes a pre-push hook as `pre-push <remote-name> <remote-url>` and
// passes the refs on stdin. Exiting non-zero aborts the push.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-gitsafe/gitsafe/bigblob"
	"github.com/go-gitsafe/gitsafe/branchdelete"
	"github.com/go-gitsafe/gitsafe/gitlink"
	"github.com/go-gitsafe/gitsafe/protect"
	"github.com/go-gitsafe/gitsafe/redact"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// A URL is the second argument. With fewer, there is nothing to judge and
	// the push is none of this hook's business.
	if len(args) >= 2 && !redact.Clean(args[1]) {
		remote := args[0]
		// The offending URL is deliberately NOT printed: repeating a secret to
		// complain about it is the mistake itself.
		fmt.Fprintf(stderr, "\ngit: refusing to push — the URL for remote %q carries a credential.\n\n", remote)
		fmt.Fprintf(stderr, "  A token in a URL is echoed by git, lands in .git/config, and ends up in\n")
		fmt.Fprintf(stderr, "  transcripts and scrollback. It has happened here before.\n\n")
		fmt.Fprintf(stderr, "  Fix the remote, then push again:\n")
		fmt.Fprintf(stderr, "      git remote set-url %s https://github.com/<org>/<repo>.git\n", remote)
		fmt.Fprintf(stderr, "      gitpush %s <branch>\n\n", remote)
		fmt.Fprintf(stderr, "  gitpush uses a credential helper, so no secret is ever on a command line.\n\n")
		return 1
	}
	// The refs are needed both to judge and to chain, so they are read once and
	// replayed. A hook that swallowed its own stdin would leave a repository's
	// own hook reading nothing and deciding on it.
	refs, readErr := io.ReadAll(stdin)
	// A part of the list that was lost is judged by nothing, so a read error is
	// refused whatever escape is set.
	if readErr != nil {
		fmt.Fprintf(stderr, "\ngit: refusing to push — the list of refs to push could not be read.\n  No escape lifts this: the part that was lost would be judged by nothing.\n\n")
		return 1
	}
	// Before every judge and every escape: a line the judges below cannot read
	// would reach them unseen whenever an earlier judge returned early (an
	// escape, a remote that is not GitHub). It is refused here, once, whatever
	// is set.
	if code := judgeReadable(refs, stderr); code != 0 {
		return code
	}
	// First: the judges below print ref names and paths, and a ref named after
	// an unpublished advisory would be echoed by them onto a public surface.
	if code := judgeGHSA(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeBranches(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeBranchDeletes(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeGitlinks(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeBigBlobs(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeMutationTemps(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeRefusalRemoved(args, refs, stderr); code != 0 {
		return code
	}
	if code := judgeBudget(args, refs, stdout, stderr); code != 0 {
		return code
	}
	return chain(args, bytes.NewReader(refs), stdout, stderr)
}

// judgeReadable refuses a push whose ref list has a line protect.ParseAll
// cannot read (a line that does not end in a local id, a remote ref and a remote
// id as git writes them, a line longer than the scanner takes). A ref source
// holding a newline is cut by git into several lines, and its fragments put
// words where object names belong, so it is refused. A push no judge could look
// at is not passed, and no escape lifts this: the way out is a ref git can name.
func judgeReadable(refs []byte, stderr io.Writer) int {
	if _, ok := protect.ParseAll(bytes.NewReader(refs)); ok {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — a line of the ref list git sent could not be read,\n"+
		"so no check could look at it. This is not lifted by an escape: push a ref whose name and source git can write on one line.\n\n")
	return 1
}

// updatesOf is what the judges that need no verdict on the list itself read.
// It reads with ParseAll (the local ref may hold spaces), so a push of a
// deleted branch, a gitlink or a big blob spelled with a spaced local ref is
// looked at by them. A line that cannot be read at all was refused by
// judgeReadable before any of them ran.
func updatesOf(refs []byte) []protect.Update {
	ups, _ := protect.ParseAll(bytes.NewReader(refs))
	return ups
}

// judgeBudget is a var so the tests of the older judges need no budgetgate.
var judgeBudget = judgeBudgetgate

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// judgeBranchDeletes refuses a ref update that deletes a branch (a zero new
// sha on refs/heads/...), whatever spelling asked for it: --delete, -d, a
// :branch refspec, --mirror or --prune. ghbranch deletes over the API, so it
// never reaches this hook and is not in its way.
func judgeBranchDeletes(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv(branchdelete.Escape) != "" {
		return 0
	}
	var found []string
	for _, u := range updatesOf(refs) {
		if u.Deleting() && branchdelete.Branch(u.RemoteRef) {
			found = append(found, protect.Branch(u.RemoteRef))
		}
	}
	if len(found) == 0 {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	fmt.Fprintf(stderr, "\ngit: refusing to delete %s on %q by push.\n\n", strings.Join(found, ", "), remote)
	fmt.Fprintf(stderr, "%s\n\n", branchdelete.Advice)
	fmt.Fprintf(stderr, "  If a branch really has to go by hand, say so on purpose:\n")
	fmt.Fprintf(stderr, "      %s=1 gitpush %s ...\n\n", branchdelete.Escape, remote)
	return 1
}

// mutationTemp matches the temp copy mutsweep (go-fleettools/mutate) leaves
// beside a source file: `.file.go.atomicwrite-2262724758`.
var mutationTemp = regexp.MustCompile(`(^|/)\.[^/]+\.atomicwrite-[0-9]+$`)

// judgeMutationTemps refuses a push whose new commits ADD a mutation-testing
// temp file. One was committed and released twice (go-fde/veracrypt v0.8.0,
// go-filesystems/smb v0.17.2); mutsweep now refuses to start with one present,
// and nothing stopped it being committed. Like the big-blob judge it reads
// every object the push sends, so a file added and deleted later still counts.
func judgeMutationTemps(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv("GITSAFE_ALLOW_ATOMICWRITE") != "" {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	var found []string
	seen := map[string]bool{}
	for _, u := range updatesOf(refs) {
		if u.Deleting() {
			continue
		}
		revArgs := []string{"rev-list", "--objects", u.LocalSHA, "--not", "--remotes=" + remote}
		if !u.Creating() {
			revArgs = append(revArgs, u.RemoteSHA)
		}
		out, err := gitOutput(revArgs...)
		if err != nil {
			continue // git cannot say: the other judges and the server still stand
		}
		// rev-list prints a blob once, under one path: a temp holding the same
		// bytes as another file would hide behind it. The log names every path
		// each commit ADDS, so both are read.
		logArgs := []string{"log", "-z", "--format=", "--name-only", "--diff-filter=A", u.LocalSHA, "--not", "--remotes=" + remote}
		if !u.Creating() {
			logArgs = append(logArgs, u.RemoteSHA)
		}
		paths := revListPaths(out)
		if added, lerr := gitOutput(logArgs...); lerr == nil {
			paths = append(paths, strings.Split(added, "\x00")...)
		}
		for _, p := range mutationTempPaths(paths) {
			if !seen[p] {
				seen[p] = true
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — it would publish %d mutation-testing temp file(s):\n\n", len(found))
	for _, p := range found {
		fmt.Fprintf(stderr, "      %s\n", p)
	}
	fmt.Fprintf(stderr, "\n  mutsweep leaves these next to a source file when it is interrupted; one\n")
	fmt.Fprintf(stderr, "  shipped in two releases. Take it out of every commit of the push, then\n")
	fmt.Fprintf(stderr, "  add `.*.atomicwrite-*` to .gitignore.\n\n")
	fmt.Fprintf(stderr, "  If this really is meant:\n")
	fmt.Fprintf(stderr, "      GITSAFE_ALLOW_ATOMICWRITE=1 gitpush %s ...\n\n", remote)
	return 1
}

// revListPaths returns the paths named in `git rev-list --objects` output.
func revListPaths(revListObjects string) []string {
	var paths []string
	for _, line := range strings.Split(revListObjects, "\n") {
		if _, p, ok := strings.Cut(line, " "); ok {
			paths = append(paths, p)
		}
	}
	return paths
}

// mutationTempPaths returns those of paths that look like a mutsweep temp
// file, in order, without duplicates.
func mutationTempPaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if mutationTemp.MatchString(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// judgeBigBlobs refuses a push that would publish a file of [bigblob.Limit]
// or more, in ANY commit it sends.
//
// A 14 MB build binary went up in go-quake1/engine#79 by `git add -A`; the
// next commit removed it, main received a squash and stayed clean, and the
// binary is still served from the pull request's head, which GitHub keeps
// and the owner cannot delete. The tree at the tip had nothing to see: the
// objects the push sends do. Binaries have no business in the history.
//
// The base is what the remote already has: the ref's old value, and every
// remote-tracking ref of the remote. A repository pushed for the first time
// has no base, and every large file in it is reported.
func judgeBigBlobs(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv("GITSAFE_ALLOW_BIGBLOB") != "" {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	var found []bigblob.Blob
	seen := map[string]bool{}
	for _, u := range updatesOf(refs) {
		if u.Deleting() {
			continue // a deletion publishes nothing
		}
		for _, b := range bigBlobsIn(u, remote) {
			if !seen[b.SHA] {
				seen[b.SHA] = true
				found = append(found, b)
			}
		}
	}
	if len(found) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — it would publish %d file(s) of %s or more:\n\n", len(found), bigblob.Human(bigblob.Limit))
	for _, b := range found {
		fmt.Fprintf(stderr, "      %s\n", b)
	}
	fmt.Fprintf(stderr, "\n  Every commit of a push is published, not only the last one: a file\n")
	fmt.Fprintf(stderr, "  added and then deleted is still in the history, and a pull request's\n")
	fmt.Fprintf(stderr, "  head keeps it on GitHub for good (the owner cannot delete refs/pull/*).\n")
	fmt.Fprintf(stderr, "  Build outputs come from `git add -A`; name files instead.\n\n")
	fmt.Fprintf(stderr, "  Take it out of every commit before pushing, for example:\n")
	fmt.Fprintf(stderr, "      git rebase -i <base>        # drop or edit the commit that added it\n")
	fmt.Fprintf(stderr, "      echo /<path> >> .gitignore\n\n")
	fmt.Fprintf(stderr, "  A large file that really belongs in the history (a corpus, a font),\n")
	fmt.Fprintf(stderr, "  say so on purpose:\n")
	fmt.Fprintf(stderr, "      GITSAFE_ALLOW_BIGBLOB=1 gitpush %s ...\n\n", remote)
	return 1
}

// bigBlobsIn lists the large blobs one ref update would send. When git cannot
// say (an unknown sha, no git at all) it says nothing: the other judges and
// the server still stand.
func bigBlobsIn(u protect.Update, remote string) []bigblob.Blob {
	revArgs := []string{"rev-list", "--objects", u.LocalSHA, "--not", "--remotes=" + remote}
	if !u.Creating() {
		revArgs = append(revArgs, u.RemoteSHA)
	}
	out, err := gitOutput(revArgs...)
	if err != nil || out == "" {
		return nil
	}
	shas, path := bigblob.Objects(strings.NewReader(out))
	if len(shas) == 0 {
		return nil
	}
	cmd := exec.Command("git", "cat-file", "--batch-check=%(objecttype) %(objectname) %(objectsize)")
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	check, err := cmd.Output()
	if err != nil {
		return nil
	}
	return bigblob.Over(bytes.NewReader(check), path, bigblob.Limit)
}

// judgeBranches refuses a write to the branch pull requests land on.
//
// It is here, in the global hook, and not only in the wrapper: the wrapper is
// what a person or an agent remembers to use, and this is what happens whatever
// they run. The rule was asked for after a fix went straight onto main by
// habit -- green, tested and reviewed by nobody.
//
// The escape is deliberate and loud rather than absent, because there are
// pushes that legitimately have nowhere else to go: an unattended repair to a
// branch protection nobody can review, a repository being bootstrapped. Setting
// GITSAFE_ALLOW_DEFAULT_BRANCH=1 for one command is an act, not an oversight,
// and it says in the transcript what was done.
func judgeBranches(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv("GITSAFE_ALLOW_DEFAULT_BRANCH") != "" {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	// This judge is the only thing standing between a push and the branch pull
	// requests land on, so a line it cannot read is a refusal, never a skip.
	ups, readable := protect.ParseAll(bytes.NewReader(refs))
	if !readable {
		fmt.Fprintf(stderr, "\ngit: refusing this push to %q: a line of the ref list git sent could not be read,\n"+
			"so it cannot be checked against the branch pull requests land on.\n\n", remote)
		return 1
	}
	def := remoteDefault(remote)
	blocked := protect.Blocked(ups, def)
	if len(blocked) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to write %s on %q — that is where pull requests land.\n\n",
		strings.Join(blocked, ", "), remote)

	// ⛔ SAY WHEN THE NAME CAME FROM A LOCAL CACHE. A branch not called main or
	// master is protected here only because refs/remotes/<remote>/HEAD says it
	// is the default one -- and that ref is written at clone time and never
	// refreshed on its own. A clone made FROM ANOTHER CLONE inherits the source
	// clone's HEAD, so it can name the source session's working branch, and
	// setting origin's URL to the real remote afterwards does not update it.
	//
	// Reported by a peer session on 2026-10-31: `gitpush --force-with-lease
	// origin flag-to-cobra` was refused as "that is where pull requests land"
	// while GitHub said the default branch was main, because that clone came
	// from another clone whose HEAD was flag-to-cobra. Clone-of-a-clone is the
	// isolation pattern this machine recommends for parallel sessions, so this
	// will happen again.
	//
	// ⛔ The guard is NOT loosened by one character. They verified the dangerous
	// direction with a local fixture rather than assuming it: with origin/HEAD
	// pointing at another branch, a push to main is STILL refused and the bare
	// repository's main did not move -- main and master are protected by NAME as
	// well, so the guard fails closed. What was missing was only the reason: a
	// reader who sees their own feature branch called the default branch has no
	// way to guess that a stale local pointer is why.
	if def != "" {
		var byPointer []string
		for _, b := range blocked {
			if !protect.Protected(b, "") {
				byPointer = append(byPointer, b)
			}
		}
		if len(byPointer) > 0 {
			fmt.Fprintf(stderr, "  %s is not main or master. It is protected because THIS CLONE's\n",
				strings.Join(byPointer, ", "))
			fmt.Fprintf(stderr, "  refs/remotes/%s/HEAD says %q is the default branch — and that is a\n", remote, def)
			fmt.Fprintf(stderr, "  local cache written at clone time, not an answer from the server. A\n")
			fmt.Fprintf(stderr, "  clone made from another clone inherits ITS head, and changing the\n")
			fmt.Fprintf(stderr, "  remote URL afterwards does not update it. Check and repair it:\n")
			fmt.Fprintf(stderr, "      git remote set-head %s --auto\n\n", remote)
		}
	}
	fmt.Fprintf(stderr, "  Work goes onto a branch and lands through a pull request, so that the\n")
	fmt.Fprintf(stderr, "  checks run against it and somebody can read it before it is the\n")
	fmt.Fprintf(stderr, "  default branch. A change pushed straight here has neither.\n\n")
	fmt.Fprintf(stderr, "  Instead:\n")
	fmt.Fprintf(stderr, "      git switch -c <a-name-that-says-what-this-does>\n")
	fmt.Fprintf(stderr, "      gitpush -u %s <that-branch>\n", remote)
	fmt.Fprintf(stderr, "      gh pr create   # and merge it once the checks are green\n\n")
	fmt.Fprintf(stderr, "  Tags are not affected: a release tag goes straight up as always.\n")
	fmt.Fprintf(stderr, "  If this really has to go on the default branch, say so on purpose:\n")
	fmt.Fprintf(stderr, "      GITSAFE_ALLOW_DEFAULT_BRANCH=1 gitpush %s ...\n\n", remote)
	return 1
}

// judgeGitlinks refuses a push that would publish a nested git repository nobody
// declared.
//
// `git add -A` records a gitlink for every directory that is itself a repository
// — a per-session agent worktree, an editor's scratch clone, a dependency
// checked out in place — and it does so in one stroke and without a word.
// Nineteen went up in a single commit here, and had to be rewritten and
// force-pushed back out.
//
// It is judged in the hook rather than in the wrapper because the mistake is not
// made by whoever remembered to use the wrapper. It is judged per REF, against
// what the remote already has, so the refusal names the push that introduces the
// gitlink and not every push into a repository that already carried one.
func judgeGitlinks(args []string, refs []byte, stderr io.Writer) int {
	if os.Getenv("GITSAFE_ALLOW_GITLINK") != "" {
		return 0
	}
	remote := "origin"
	if len(args) >= 1 && args[0] != "" {
		remote = args[0]
	}
	found := map[string][]string{} // ref -> paths
	var order []string
	for _, u := range updatesOf(refs) {
		if u.Deleting() {
			continue // a deletion publishes nothing
		}
		bad := undeclaredIn(u, remote)
		if len(bad) == 0 {
			continue
		}
		if _, seen := found[u.RemoteRef]; !seen {
			order = append(order, u.RemoteRef)
		}
		found[u.RemoteRef] = append(found[u.RemoteRef], bad...)
	}
	if len(order) == 0 {
		return 0
	}
	fmt.Fprintf(stderr, "\ngit: refusing to push — this publishes a nested git repository that nothing declares.\n\n")
	for _, ref := range order {
		fmt.Fprintf(stderr, "  %s adds:\n", ref)
		for _, p := range found[ref] {
			fmt.Fprintf(stderr, "      %s\n", p)
		}
	}
	fmt.Fprintf(stderr, "\n  A directory that is itself a repository is recorded as a GITLINK: a commit\n")
	fmt.Fprintf(stderr, "  id and nothing else. `git add -A` records one for every such directory it\n")
	fmt.Fprintf(stderr, "  finds, silently and all at once — agent worktrees, an editor's scratch\n")
	fmt.Fprintf(stderr, "  clone, a dependency checked out in place. Nineteen went up here once.\n\n")
	fmt.Fprintf(stderr, "  Take them out of the commit and ignore the directory:\n")
	fmt.Fprintf(stderr, "      git rm -r --cached %s\n", order0(found, order))
	fmt.Fprintf(stderr, "      git commit --amend --no-edit\n")
	fmt.Fprintf(stderr, "      echo /%s/ >> .gitignore\n\n", topDir(order0(found, order)))
	fmt.Fprintf(stderr, "  A real submodule is declared in .gitmodules and is not refused. If this one\n")
	fmt.Fprintf(stderr, "  really belongs in the tree, say so on purpose:\n")
	fmt.Fprintf(stderr, "      GITSAFE_ALLOW_GITLINK=1 gitpush %s ...\n\n", remote)
	return 1
}

// order0 is the first offending path, for the example command in the message.
func order0(found map[string][]string, order []string) string {
	if len(order) == 0 || len(found[order[0]]) == 0 {
		return "<path>"
	}
	return found[order[0]][0]
}

// topDir is the first path segment, which is what a .gitignore line wants.
func topDir(p string) string {
	if i := strings.IndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return p
}

// undeclaredIn returns the gitlinks this one ref update would add.
//
// The base is what the remote already has for this ref; for a ref being created
// it is the remote's default branch, so that branching off a tree that already
// holds a submodule does not read as introducing one. When there is no base at
// all — a repository being pushed for the first time — every gitlink in the tip
// is genuinely being published, and every one is reported.
func undeclaredIn(u protect.Update, remote string) []string {
	tip, err := lsGitlinks(u.LocalSHA)
	if err != nil || len(tip) == 0 {
		return nil // cannot read it, or there is nothing of the kind: say nothing
	}
	base := u.RemoteSHA
	if u.Creating() {
		base = remoteHead(remote)
	}
	var was []string
	if base != "" {
		was, _ = lsGitlinks(base)
	}
	declared := map[string]bool{}
	if out, err := gitOutput("show", u.LocalSHA+":.gitmodules"); err == nil {
		declared = gitlink.Declared(strings.NewReader(out))
	}
	return gitlink.Undeclared(tip, was, declared)
}

// lsGitlinks lists the nested repositories recorded in a commit's tree.
func lsGitlinks(commit string) ([]string, error) {
	out, err := gitOutput("ls-tree", "-r", commit)
	if err != nil {
		return nil, err
	}
	return gitlink.Paths(strings.NewReader(out)), nil
}

// remoteHead is the commit the remote's default branch points at locally, or ""
// when there is none to compare against.
func remoteHead(remote string) string {
	ref, err := gitOutput("symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	sha, err := gitOutput("rev-parse", ref)
	if err != nil {
		return ""
	}
	return sha
}

// remoteDefault asks the remote what its default branch is called, and answers
// "" when it will not say.
//
// Not fatal when it fails: main and master are protected anyway, and a guard
// that needed the network to work would be a guard that stops working on a
// train.
//
// ⛔ WHAT IT READS IS A LOCAL CACHE, NOT THE SERVER. refs/remotes/<remote>/HEAD
// is written once at clone time and never refreshed on its own, which is why
// judgeBranches says so when a refusal rests on it: see the comment there.
//
// A var so a test can replace it. The alternative -- a bare repository, a
// clone of it and `git remote set-head` per case -- makes every test of the
// message depend on git's behaviour in a temporary directory, and the thing
// under test here is what the guard SAYS.
var remoteDefault = func(remote string) string {
	ref, err := gitOutput("symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(ref, remote+"/")
}

// chain runs the repository's own pre-push hook, if it has one.
//
// Setting core.hooksPath globally makes git look ONLY there, which would
// silently disable any hook a repository installs for itself. Nothing on this
// machine has one today, and a guard that quietly breaks a future one would be a
// poor trade for the protection it gives.
func chain(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	dir, err := gitOutput("rev-parse", "--git-dir")
	if err != nil {
		return 0 // not a repository, or git cannot say: nothing to chain to
	}
	local := filepath.Join(dir, "hooks", "pre-push")
	info, err := os.Stat(local)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return 0
	}
	cmd := exec.Command(local, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if ok := asExit(err, &ee); ok {
			return ee.ExitCode()
		}
		fmt.Fprintf(stderr, "git-pre-push-guard: %s: %v\n", local, err)
		return 1
	}
	return 0
}

func gitOutput(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func asExit(err error, target **exec.ExitError) bool {
	for err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			*target = ee
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
