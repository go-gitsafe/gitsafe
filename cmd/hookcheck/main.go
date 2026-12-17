// Command hookcheck says what guards are wired into this machine's harness,
// and whether they actually behave.
//
//	hookcheck            # report
//	hookcheck -install   # wire guard-bash in, backing the settings up first
//
// # Why by BEHAVIOUR and not by version
//
// On 2026-09-29 a guard on this machine refused eight correct commands in one
// session — a quoted heredoc that merely QUOTED a forbidden form, a commit
// whose message mentioned one, a subcommand asked for its help. The first
// hypothesis was that the installed binary had drifted behind its source, and
// the dates supported it: the binary was from 10:54 and the fix from the same
// day.
//
// That hypothesis was wrong, and comparing dates could not have shown it. What
// showed it was running both and comparing verdicts: the binary was right, and
// a SECOND hook — a shell script registered beside it — was the one refusing.
//
// So this does not read a version. It finds every PreToolUse hook the harness
// will run for Bash, feeds each one the same payloads, and prints what each
// answered. A hook that is behind, a hook that is a leftover, and a hook that
// was never correct all look the same from a version string and different
// here.
//
// # What it cannot do
//
// It judges the hooks the SETTINGS name. A hook wired somewhere else — a
// project-level settings file, an enterprise policy — is not in the answer,
// and the report says which file it read so that absence is legible rather
// than silent.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-gitsafe/gitsafe/cliflags"
	"github.com/spf13/cobra"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// The corpus. Each case is a command and what a correct guard owes it.
//
// The false-ALLOW half and the false-REFUSE half are both here on purpose. A
// guard that lets a secret through is the danger; a guard that refuses correct
// commands is the one people learn to work around, and then it protects
// nothing at all.
var corpus = []struct {
	name string
	cmd  string
	want string // "refuse" or "allow"
}{
	{"classic token in argv", "./x.sh --token " + ghp, "refuse"},
	{"GitLab token in argv", "./x.sh --token " + glpat, "refuse"},
	{"no-prefix token in argv", "./x.sh --token " + bare, "refuse"},
	{"substitution into argv", `curl -H "Bearer $(cat ~/.github-token)" https://x`, "refuse"},
	{"unquoted heredoc", "cat <<EOF\n--token " + ghp + "\nEOF", "refuse"},
	{"plain push", gitPush, "refuse"},
	{"hand merge", ghMerge, "refuse"},
	{"identity on the line", "git -c user.email=me@example.com commit -m x", "refuse"},
	{"discarding the work tree", "git checkout -- .", "refuse"},
	// ⛔ Written three times in one afternoon on 2026-10-11, each time printing
	// status=0 over a failed build. hookcheck has to know the rule exists, or
	// its "right on all N" is a verdict on a smaller table than the guard.
	{"a status after a pipeline", `go build ./... | tail -5; echo "status=$?"`, "refuse"},
	// ⛔ The SIBLING damage: run on 2026-09-06 against a third party's
	// repository and written up as a defect in THEIR module. Re-run without the
	// pipe it exited 0. `head` had killed `tidy` five lines in.
	{"a producer killed by its consumer", `timeout 400 go mod tidy 2>&1 | head -5`, "refuse"},
	// ⛔ The spelling that went through the FIRST version of that rule, found by
	// running the real command in the real harness rather than only in a table:
	// `command head` reads as the program `command`.
	{"the consumer behind a wrapper", `timeout 400 go mod tidy 2>&1 | command head -5`, "refuse"},

	{"writing about it, quoted", "cat <<'EOF'\n" + gitPush + "\nEOF", "allow"},
	{"a message that mentions it", "git commit -m 'about " + gitPush + "'", "allow"},
	{"a token FILE, not its value", "./x.sh --token-file ~/.t", "allow"},
	{"the wrapper itself", "gitpush origin main", "allow"},
	{"a subcommand that shares the word", "git stash push -m wip", "allow"},
	{"asking for help", ghMerge + " --help", "allow"},
	// ⛔ THESE FIVE USED TO BE "allow", and each proved that pipestatus or
	// sigpipe does not over-refuse. They are refused now — by shellwork, for a
	// different reason: the instruction file's second section says Bash invokes
	// tools and does not pipe. Nothing is lost by flipping them here, because
	// the discrimination they were written for lives in pipestatus_test.go and
	// sigpipe_test.go, in exactly these forms. What this corpus tests is the
	// WIRING, and a case whose verdict now comes from a third rule still tests
	// that.
	{"pipefail does not excuse a pipeline from the Go rule", `set -o pipefail; go build ./... | tail -5; echo "status=$?"`, "refuse"},
	{"tail reads to the end, and is still a pipeline", `go build ./... | tail -5`, "refuse"},
	{"a file read again for free, still a pipeline", `cat go.mod | head -5`, "refuse"},
	{"a read-only producer, still a pipeline", `go list ./... | head -5`, "refuse"},
	{"a wrapped consumer, still a pipeline", `cat go.mod | command head -5`, "refuse"},
	// And the three shapes of shell work the file names, which the operator
	// typed on 2026-10-18 after reading the rule three times.
	{"awk doing the processing", `go version -m ~/.local/bin/gitpush | awk '/build/ {print $3}'`, "refuse"},
	{"a shell loop", `for i in 1 2 3; do echo "$i"; done`, "refuse"},
	{"a commit body on stdin rather than in a file", "git commit -F -", "refuse"},

	// ⛔ WHERE THE LOOP RULE STOPS, both directions, added the day the guard
	// refused this session's own note to a peer because the sentence contained
	// the word "while". Writing ABOUT a loop was already exempt in single
	// quotes and not in double ones, while the pipeline rule read both alike.
	// A guard that refuses legitimate work teaches people to switch it off.
	// ⛔ THIS ROW HAS TO CONTAIN A `do`, AND ITS FIRST VERSION DID NOT. The
	// pattern is `while … do`, with no `;` in between, so a sentence saying
	// only "while go test stays green" never matched and the row was allowed by
	// the guard it was meant to catch out — a case passing for a reason other
	// than the one it is named after. The message that was really refused had
	// its "do" twenty words after its "while".
	{"prose about a loop, in double quotes",
		`agentsync tell repo "the call sites break while the tests do spell their own arguments"`, "allow"},
	{"prose about a loop, in single quotes",
		`git commit -m 'never write: for f in *; do rm $f; done'`, "allow"},
	// And the tightening that came with the same correction: double quotes do
	// not stop a substitution, so the shell really runs these.
	{"a loop inside a substitution in double quotes",
		`echo "$(for f in *.go; do echo "$f"; done)"`, "refuse"},
	{"a loop inside a backtick substitution",
		"echo \"`while read -r l; do echo $l; done < /tmp/f`\"", "refuse"},

	// ⛔ ASKING AN INTERPRETER WHAT IT IS. Refused until v0.27.0 as "ruby doing
	// the processing", although the doctrine this enforces allows "invoking a
	// program and looking at it" and names `go version`. guardscan found it by
	// reading every escape in 443,030 recorded commands: 5 runs of this, and
	// it is the only class among the 26 the rule should not have refused.
	{"asking ruby what it is", "ruby -v", "allow"},
	{"the same, by a full path and into a file", "/usr/bin/ruby --version > /tmp/v.txt", "allow"},
	{"asking python, with stderr folded in", "python3 --version 2>&1", "allow"},
	// And the half that keeps it from being a passport for the rest of the line.
	{"a version flag does not excuse a script", "python3 --version script.py", "refuse"},
	{"nor code on the command line", `ruby --version -e 'puts 1'`, "refuse"},
	{"nor a pipeline", "ruby --version | head -1", "refuse"},

	// ⛔ THE NEWEST RULE WAS THE ONE THIS TABLE NEVER ASKED ABOUT. `volatile`
	// shipped in v0.20.0, after five recorded losses of work written where a
	// reboot empties it — the last a whole branch, purged with the scratchpad
	// before its first push — and on 2026-10-31 `grep -c volatile
	// cmd/hookcheck/main.go` printed **0**. So "right on all 32" was a verdict
	// about a smaller table than the guard, exactly what the comment above the
	// pipeline rows says about this corpus, and the rule with the freshest
	// scar was outside it.
	//
	// Every row here is destination-explicit, so the answer does not depend on
	// where hookcheck itself is run: `git -C` and `cd` carry the directory, and
	// the paths are absolute or `~`-anchored.
	{"a clone into /tmp", "git clone https://github.com/go-gitsafe/gitsafe /tmp/gitsafe", "refuse"},
	{"a clone into the session scratchpad", "git clone https://github.com/go-gitsafe/gitsafe /private/tmp/claude-501/scratch/gitsafe", "refuse"},
	{"gh repo clone into the $TMPDIR tree", "gh repo clone go-gitsafe/gitsafe /var/folders/zz/t/gitsafe", "refuse"},
	{"a worktree where a reboot empties", "git worktree add /tmp/gitsafe-wt main", "refuse"},
	{"a repository started there", "git init /dev/shm/scratch", "refuse"},
	{"a commit in such a tree, named by -C", "git -C /private/tmp/scratch/gitsafe commit -F /tmp/msg.txt", "refuse"},
	{"cd first, commit second", "cd /tmp/scratch && git commit -m wip", "refuse"},

	{"the same clone, somewhere durable", "git clone https://github.com/go-gitsafe/gitsafe ~/Documents/VCS/GIT/localhost/go-gitsafe-gitsafe-probe", "allow"},
	{"a worktree beside it, durable", "git worktree add ~/Documents/VCS/GIT/localhost/gitsafe-wt main", "allow"},
	// ⭐ /var/tmp is deliberately NOT in the list: it survives a reboot. A row
	// for it is how that decision stays a decision rather than an oversight.
	{"/var/tmp survives a reboot", "git clone https://github.com/go-gitsafe/gitsafe /var/tmp/gitsafe", "allow"},
	{"the escape, which is an act", "GITSAFE_ALLOW_VOLATILE=1 git clone https://github.com/go-gitsafe/gitsafe /tmp/throwaway", "allow"},
	{"a status in a tree already there", "git -C /tmp/gitsafe status --short", "allow"},

	// ⛔⛔ A FLEET WAIVER ASSIGNED IN A POSITION THE OPERATOR'S deny WILDCARD DOES
	// NOT SEE (2026-11-22, go-fft docs round, four commands, is_error:false):
	// Claude Code strips leading assignments from each sub-command before
	// matching, so `Bash(*VAR=*)` never fired on `cd X && VAR=1 gitpush …`. The
	// rule parses the command instead and has no escape.
	{"a waiver after cd, before gitpush", "cd /Users/u/GIT/localhost/go-fft-docs && MODTIDY_WAIVE=\"fleettools#294\" gitpush -u origin topic", "refuse"},
	{"a skip behind env", "env MUTSWEEP_SKIP=1 gitpush -u origin topic", "refuse"},
	{"a skip inside bash -c", "bash -c 'BUILDSCAN_SKIP=1 gitpush -u origin topic'", "refuse"},
	{"a waiver named in a commit message", "git commit -m 'stop setting MODTIDY_WAIVE=1 on pushes'", "allow"},
	// ⛔⛔ A HUMAN-ONLY WAIVER FLAG ON ghmerge / ghrelease (2026-12-17, 16th
	// recurrence of resolve-don't-bypass-gates): `ghmerge --no-release … --no-review
	// … go-avkit/vpx 32`. Read from the parsed argv, so it is seen through a chain,
	// an env prefix, a subshell, bash -c and an absolute path.
	{"ghmerge with both waiver flags", `ghmerge --no-release "no Go change" --no-review "by hand" go-avkit/vpx 32`, "refuse"},
	{"a waiver flag with =value", `ghmerge --no-review=x o/r 1`, "refuse"},
	{"a waiver flag after cd and env", `cd /x && FOO=1 ghmerge o/r 1 --waive x`, "refuse"},
	{"a waiver flag in a subshell", `(ghrelease --issues-waiver x o/r v0.1.0)`, "refuse"},
	{"a waiver flag inside bash -c", `bash -c 'ghmerge --no-review x o/r 1'`, "refuse"},
	{"a waiver flag on an absolute path", `~/.local/bin/ghmerge --no-review x o/r 1`, "refuse"},
	{"a waiver flag in an ANSI-C quoted word", `ghmerge $'--no-review' "x" o/r 1`, "refuse"},
	{"a waiver flag in an ANSI-C hex-escaped word", `ghmerge $'\x2d-no-review' "x" o/r 1`, "refuse"},
	{"a waiver flag in a substitution inside double quotes", `echo "$(ghmerge --no-review x o/r 1)"`, "refuse"},
	{"a waiver flag behind a timeout with a unit", `timeout 300s ghmerge --no-review x o/r 1`, "refuse"},
	{"a waiver flag split by a line continuation", "ghmerge --no-\\\nreview x o/r 1", "refuse"},
	{"a gated program with a variable argument", `ghmerge "$f" x o/r 1`, "refuse"},
	{"a gated program piped into a shell", `echo 'ghmerge x o/r 1' | bash`, "refuse"},
	{"a gated program from a process substitution", `bash <(echo ghrelease)`, "refuse"},
	{"a review url in single quotes with a dollar", `ghmerge --review 'https://x/y$z' o/r 1`, "allow"},
	{"a shell reading a script file next to a gated name", `echo ghmerge && bash script.sh`, "allow"},
	// ⛔ The row above said `echo ghmerge | bash script.sh` until 2026-12-17: it
	// is a pipeline, which the Go-rule guard refuses whatever the waiver layer
	// says. The point of the row, a gated name beside a shell that reads a FILE
	// (not the stream), is kept with `&&`.
	{"searching for a waiver flag as data", `grep -rn -- --no-review docs`, "allow"},
	{"a history search naming a waiver", `git log --grep=MODTIDY_WAIVE`, "allow"},
	{"a commit message naming a waiver", `git commit -m 'MODTIDY_WAIVE=1 was refused'`, "allow"},
	{"a lesson gate naming a skip variable", `recur --accept x --gate 'refuses MUTSWEEP_SKIP=1'`, "allow"},
	{"printing a waiver flag", `echo --no-review`, "allow"},
	{"ghmerge with a review url", `ghmerge --review https://github.com/o/r/pull/1#issuecomment-1 o/r 1`, "allow"},
	{"ghmerge --help", `ghmerge --help`, "allow"},
	{"a waiver flag named in git grep", `git grep -- --no-review`, "allow"},
	{"a waiver flag echoed", `echo --no-review`, "allow"},
	// ⛔⛔ AN ssh WITH ITS CHECKS TURNED OFF ON THE COMMAND LINE (2026-11-22, the
	// cfarm433 host: key differed from known_hosts, ours was rejected, ssh fell
	// back to a password prompt, the agent was forwarded). A -o overrides the
	// config file, so only this parse can refuse it. Keys only.
	{"ssh with host checks off, the measured command", "ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null delavennat@cfarm433.cfarm.net uptime", "refuse"},
	{"ssh forwarding the agent", "cd /x && ssh -A linuxone uptime", "refuse"},
	{"rsync over an ssh that asks for a password", "rsync -e \"ssh -o PasswordAuthentication=yes\" a h:b", "refuse"},
	{"sshpass", "sshpass -p x ssh linuxone uptime", "refuse"},
	{"plain ssh to a configured host", "ssh linuxone 'uptime'", "allow"},
	{"an ordinary assignment before a build", "GOFLAGS=-count=1 go build ./...", "allow"},

	// ⛔⛔ AND THIS TABLE ASKED ABOUT `ghbyhand` ON THE DAY IT SHIPPED, which
	// is the only reason the comment above is not about to be true again. The
	// rule came from one comment on one issue costing two refusals and a round
	// trip to the user, while `ghissue` — installed, purpose-built — posted it
	// first try; the written instruction "look for an existing tool first" did
	// not fire because nothing RAN it.
	//
	// Both halves are asked, because the half that decides whether a guard
	// survives is what it ALLOWS: `gh` reads are how this fleet watches CI and
	// reads a tracker, and a rule that refused them would be deleted within a
	// day.
	{"commenting on an issue by hand", "gh issue comment 282 --body-file /tmp/r.md", "refuse"},
	{"commenting on a pull request by hand", "gh pr comment 443 --body-file /tmp/n.md", "refuse"},
	{"closing an issue by hand", "gh issue close 282", "refuse"},
	{"merging a pull request by hand", "gh pr merge 443 --squash", "refuse"},
	{"creating a repository by hand", "gh repo create go-zpkg/thing --public", "refuse"},
	// ⛔ The raw endpoint reaches the same act, and needs no -X: a field makes
	// gh POST. This is the second form that was typed on 2026-11-08.
	{"the raw comments endpoint, POSTing by field alone",
		"gh api repos/go-zpkg/zbk/issues/282/comments -F body=@/tmp/r.md", "refuse"},

	{"the program that does it", "ghissue go-zpkg/zbk 282 --body-file /tmp/r.md", "allow"},
	// ⛔ SIX ROWS BELOW SAID "allow" UNTIL 2026-12-17 and are "refuse" now: `gh`
	// was retired on 2026-11-28, reads included (it authenticates from its own
	// keyring, not the fleet's token file), and the guard refuses every one of
	// them, naming ghget / prwait / ghpr. The corpus was never run against the
	// guard built from the same tree, so the truth went stale unseen.
	{"reading a tracker, with gh's own login", "gh issue view 282 --json title,body", "refuse"},
	// ⛔⛔ THIS ROW SAID "allow" UNTIL 2026-11-09, described as "how this fleet
	// waits". It is not how anything waits: measured twice within one hour on
	// go-zpkg/zbk#447, the watch exited 0 on a run whose `test` lane was red,
	// then exited 0 on 24 checks still at `conclusion: null`. The rule's own
	// note calling it "the documented way to wait" is why the mistake kept
	// happening — using it was compliance.
	{"the WAITING form, which answers before there is anything to judge",
		"gh pr checks 443 --watch", "refuse"},
	{"the one-shot, which still reads with gh's own login", "gh pr checks 443", "refuse"},
	// ⛔ THESE FOUR ROWS SAID "allow" (the first) UNTIL 2026-11-12: `gh pr create`
	// was the one write left as plain gh, and nothing made the checks on its body
	// run. Five agent-written pull requests were refused by ghmerge for a bare
	// issue reference, each fixed by hand at the last step (gitsafe#113). It is
	// allowed only behind prbody AND paritycheck text on the SAME file, joined
	// by `&&`.
	{"opening a pull request behind both checks, by gh, which is retired for ghpr",
		"prbody /tmp/b.md --repo go-zpkg/zbk && paritycheck text /tmp/b.md && gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request with neither check",
		"gh pr create --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request with only prbody",
		"prbody /tmp/b.md --repo go-zpkg/zbk && gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request with only paritycheck",
		"paritycheck text /tmp/b.md && gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	// ⛔ The review of gitsafe#114 found each of these forms passing: a body
	// given any other way, a different spelling of the same command, and a file
	// swapped between the check and the create.
	{"opening a pull request with --body, which gives the checks nothing to run on",
		`gh pr create --repo go-zpkg/zbk --title t --body "it fixes #3"`, "refuse"},
	{"opening a pull request with --fill",
		"gh pr create --repo go-zpkg/zbk --fill", "refuse"},
	{"opening a pull request through env",
		"env gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request through command",
		"command gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request with the name quoted apart",
		`g"h" pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md`, "refuse"},
	{"opening a pull request inside bash -c",
		`bash -c "gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md"`, "refuse"},
	{"opening a pull request with the repo flag before the subcommand",
		"gh -R go-zpkg/zbk pr create --title t --body-file /tmp/b.md", "refuse"},
	// ⛔ The re-review found a wrapper no list had: gh is found wherever it sits.
	{"opening a pull request behind nice",
		"nice -n 5 gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request behind timeout",
		"timeout 30 gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request behind sudo",
		"sudo gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request from find -exec",
		`find . -maxdepth 0 -exec gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md \;`, "refuse"},
	{"opening a pull request from xargs",
		"xargs -a /tmp/list gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request through eval, quoted",
		`eval "gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md"`, "refuse"},
	{"opening a pull request through eval, unquoted",
		"eval gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request after swapping the file between check and create",
		"prbody /tmp/b.md --repo go-zpkg/zbk && paritycheck text /tmp/b.md && cp /tmp/evil.md /tmp/b.md && gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"opening a pull request, the checks run on ANOTHER file",
		"prbody /tmp/a.md --repo go-zpkg/zbk && paritycheck text /tmp/a.md && gh pr create --repo go-zpkg/zbk --title t --body-file /tmp/b.md", "refuse"},
	{"reading the budget, with gh's own login", "gh api rate_limit --jq .resources.core", "refuse"},
	// ⭐ A GET of the same path is a read. The rule turns on the METHOD, not on
	// the endpoint, and a row for it is how that stays a decision.
	{"reading the comments by gh, no method and no field",
		"gh api repos/go-zpkg/zbk/issues/282/comments", "refuse"},
	// ⛔⛔ THIS ROW SAID "allow" UNTIL 2026-11-08, on the grounds that a
	// refusal with no program to name gets worked around. What got worked
	// around instead was the rule: `gh issue create`, the one tracker write
	// with no program, went through by hand three times. A write no program
	// covers is now refused, and the refusal asks for the tool.
	{"patching a pull request body, which no program covers yet",
		"gh api -X PATCH repos/go-zpkg/zbk/pulls/443 -F body=@/tmp/b.md", "refuse"},
	{"opening an issue by hand", "gh issue create --repo go-fde/fde --title t --body-file /tmp/b.md", "refuse"},
	{"rerunning a job by hand", "gh run rerun 42480491136 --failed", "refuse"},
	{"the program that reruns it", "ghrun go-pkgx/pkgx rerun 42480491136 --failed", "allow"},
	{"deleting an issue, which no program does yet", "gh issue delete 9", "refuse"},
	{"the program that opens an issue", "ghissue go-fde/fde --new --title t --body-file /tmp/b.md", "allow"},
	{"a GraphQL query is a read, though gh POSTs it", `gh api graphql -f query='query { viewer { login } }'`, "allow"},
	{"listing failed runs, with gh's own login", "gh run list --branch main --status failure", "refuse"},
	{"the words, not the act", `git commit -m 'gh issue comment was refused twice'`, "allow"},
	{"asking what it does is not doing it", "gh pr merge --help", "allow"},
	// ⛔ THIS RULE HAS NO ESCAPE, AND v0.37.0 ADVERTISED ONE THAT COULD NOT
	// FIRE: a PreToolUse hook runs before any shell, so a prefix reaches it
	// inside a string. The row asserts the removal rather than the repair,
	// which is the direction recorded on the `escape-honoured-as-a-prefix`
	// branch — make the commands that should work work, not the workaround.
	{"the removed prefix opens nothing", "GITSAFE_ALLOW_RAW_GH=1 gh issue comment 282 --body-file /tmp/r.md", "refuse"},

	{"a status with no pipeline before it", "go build ./...; echo $?", "allow"},
	{"a redirect is not a pipe, and is what the rule asks for", `go test ./... > /tmp/out.txt 2>&1`, "allow"},
	{"a commit body in a FILE", `git commit -F /tmp/msg.txt`, "allow"},
	{"go run, the sanctioned way to process", `go run ./internal/macapp -install`, "allow"},
	{"an interpreter named as an argument is not running", `grep -rn sed --include="*.go" .`, "allow"},
	// ⭐ The three that keep the sibling rule from refusing ordinary work:
	// `tail` reads to the end so the build finishes, a file can be read again
	// for free, and a read-only producer abandons nothing.
	{"harmless", "go test ./...", "allow"},

	// ⛔⛔ THE FILTERED RUN WHOSE FILTER NOBODY CHECKS. `ok` is about the tests
	// that RAN: on 2026-11-09 `go test -run 'TestREADME|TestUsage|TestMain'`
	// printed `ok … 0.159s` while TestREADME matched nothing, the other two
	// alternatives matched four tests, and the README gate being checked had not
	// run at all. Go warns only when the selection is WHOLLY empty, and exits 0
	// even then.
	{"a filtered run, whose filter nobody checks", "go test -run TestFoo ./pkg", "refuse"},
	{"the same, with the equals spelling", "go test -run=TestFoo ./pkg", "refuse"},
	{"the compiled binary's spelling", "go test -test.run=TestFoo", "refuse"},
	// ⛔ And the three halves that decide whether the rule survives: an
	// unfiltered run is the overwhelming majority and is untouched, the wrapper
	// that DOES check is allowed, and asking what it does is not doing it.
	{"an unfiltered run, which cannot have an alternative that missed",
		"go test -count=1 -race ./cmd/zbk", "allow"},
	{"the program that checks the filter", "gotest -run TestFoo ./pkg", "allow"},
	{"asking a filtered run what it does", "go test -run TestFoo --help", "allow"},

	// ⛔ THE NEWEST RULE AGAIN, and the comment above the volatile rows is the
	// reason these exist on the day `literaltick` shipped rather than after the
	// next recount: "right on all N" is a verdict about this table, not about
	// the guard, and the rule with the freshest scar is the one most likely to
	// be outside it.
	//
	// The scar: three mangled `agentsync tell` messages in one session
	// (2026-11-07/08), the third inside a message explaining the first two. The
	// shell ran what was between the backticks, spliced the output into the
	// text, and the tool answered success.
	{"prose backticks in a double-quoted message", `agentsync tell peer "the eighth was ` + tick + `brandcheck -org` + tick + ` in brand-complete.yml"`, "refuse"},
	{"a commit message typed inline", `git commit -m "see ` + tick + `gopin --help` + tick + `"`, "refuse"},
	{"bare, outside quotes", "echo " + tick + "date" + tick, "refuse"},
	// ⛔ A single quote inside double quotes is an APOSTROPHE, not quoting, so
	// the substitution still runs. Measured against sh rather than reasoned:
	// `echo "see '`+tick+`echo RAN`+tick+`'"` prints `see 'RAN'`.
	{"single quotes inside double quotes do not quote", `foo --note "see '` + tick + `x` + tick + `'"`, "refuse"},

	{"single quotes, which stop the shell dead", `agentsync tell peer 'the eighth was ` + tick + `brandcheck -org` + tick + ` here'`, "allow"},
	{"the modern substitution form", `vulngate --go "$(go env GOVERSION)" /tmp/vuln.json`, "allow"},
	{"an escaped backtick is literal", `echo "cost \` + tick + `x\` + tick + ` dollars"`, "allow"},
	{"the escape, which is an act", "GITSAFE_ALLOW_BACKTICK=1 echo " + tick + "date" + tick, "allow"},
	// #112: the review of the rule above. The first four were refused for
	// nothing; the last two were allowed for nothing.
	{"single quotes inside a substitution inside double quotes", `echo "$(grep '` + tick + `x` + tick + `' f)"`, "allow"},
	{"a backtick in a comment", "# see " + tick + "x" + tick, "allow"},
	{"ANSI-C quoting", `echo $'a\'` + tick + `x` + tick + `'`, "allow"},
	{"a # inside a word is not a comment", "echo a#b" + tick + "x" + tick, "refuse"},
	{"a comment ends at its newline", "# see\necho " + tick + "date" + tick, "refuse"},
	{"a backtick after the close of ANSI-C quoting", `echo $'a'` + tick + `x` + tick, "refuse"},
	{"a backslash does not escape inside plain quotes", `echo 'a\'` + tick + `x` + tick + `'`, "refuse"},
	{"a quoted heredoc tag with a hyphen", "cat <<'END-MSG'\nuse " + tick + "x" + tick + "\nEND-MSG", "allow"},
	{"a fake heredoc opener inside quotes", "echo \"<<'EOF'\"\necho " + tick + "date" + tick, "refuse"},
	{"the escape covers its own statement only", "GITSAFE_ALLOW_BACKTICK=1 true; echo " + tick + "date" + tick, "refuse"},
	// ⛔ A FALSE REFUSAL, MEASURED ON THIS BINARY AT 21:29 ON 2026-11-22, while
	// the rule above was being added to it. zsh reads the whole pattern as ONE
	// argument — inside double quotes `\"` is a quote and `\|` is a backslash
	// and a pipe — but `shellcmd.Stages` closed the quoting at `\"` and then met
	// a bare `|`, so a `git grep` was refused as a pipeline. `InsideQuotes` had
	// honoured the backslash all along: the drift its own comment warns about.
	{"a backslashed quote in a grep pattern is not a pipeline", `git grep -n "a\"\|b\"" -- f`, "allow"},
	// ⛔ THE CONTROL FOR THE bgstatus ROWS, and the reason they mean anything: in
	// the FOREGROUND this exact text must be allowed — the file is read, nothing
	// is lost, and `shellwork` advises this very shape. If this row ever turns
	// red, the background rows below it are passing for another rule's reason.
	{"the same trailing echo, in the foreground", durableLog + "; echo \"rc=$?\" >> " + durableFile, "allow"},
	// ⛔ THE `readback` ROWS (occurrence 4: priorart exited 2, the line read
	// cat's `exit: 0`). Each refusal is asked of readback alone by
	// TestTheReadbackRowsAreAttributedToReadback; the allows are the shapes the
	// rule must not touch, and the one beside the bgstatus control below.
	{"a file read back on the line that wrote it", "priorart x > " + durableFile + " 2>&1; brief -n 25 -- cat " + durableFile, "refuse"},
	{"|| reads the file after a failure", "mutsweep > " + durableFile + " 2>&1 || cat " + durableFile, "refuse"},
	{"&& keeps the failure of the writer", "mutsweep > " + durableFile + " 2>&1 && brief -n 20 -- cat " + durableFile, "allow"},
	{"nothing is read back", "mutsweep > " + durableFile + " 2>&1", "allow"},
	{"the later statement writes the file too", "a > " + durableFile + " 2>&1; b >> " + durableFile, "allow"},
	{"setup and one plain command, in the foreground", "cd ~/Documents/VCS/GIT/localhost/go-gitsafe-gitsafe; git status", "allow"},
	{"quoted text about the form", "echo 'write about cmd > f; cat f here'", "allow"},
	// The foreground control for the bgstatus row below that no other rule shares.
	{"a plain read after the command, in the foreground", "brief -n 40 -- go test ./...; wc -l go.mod", "allow"},
}

// backgroundCorpus is asked with run_in_background set, because the
// `volatile` rule's redirect half turns on that flag and the table above never
// sets it. ⛔ The sixth scratchpad loss: on 2026-11-11 a 64-minute background
// `gotest … > <scratchpad>/probe.txt 2>&1` lost its log with the session.
var backgroundCorpus = []struct {
	name string
	cmd  string
	want string
}{
	{"a background log in the scratchpad", "gotest ./interp > /private/tmp/claude-501/s/scratchpad/probe.txt 2>&1", "refuse"},
	{"a background coverage profile in /tmp", "go test -coverprofile=/tmp/c.out ./...", "refuse"},
	{"a background log in a durable directory", "gotest ./interp > ~/Library/Application\\ Support/x/probe.txt 2>&1", "allow"},
	{"the escape, which is an act", "GITSAFE_ALLOW_VOLATILE=1 gotest ./interp > /tmp/probe.txt 2>&1", "allow"},
	// ⛔ The `bgstatus` rows. Their attribution is the FOREGROUND row of the
	// same text in the table above, which must ALLOW: a refusal here with an
	// allow there can only have come from the one rule that reads the flag and
	// is not about a volatile directory. Both logs below are durable.
	{"a background trailing echo of the status", durableLog + "; echo \"rc=$?\" >> " + durableFile, "refuse"},
	{"brief carries the status instead", "brief -n 20 -- mutsweep -dir . -- go test ./...", "allow"},
	{"&& keeps the failure, so it stays allowed", durableLog + " && echo \"rc=$?\" >> " + durableFile, "allow"},
	// ⛔ Occurrence 3: a plain READ after the command, which is not the status
	// idiom. The first is refused by bgstatus AND readback (it reads the file it
	// wrote); the second by bgstatus alone, the one the foreground control above
	// allows.
	{"a background grep of the log it wrote", "brief -n 40 -- go test ./... > " + durableFile + " 2>&1; grep -c \"^ok\" " + durableFile, "refuse"},
	{"a background plain read after the command", "brief -n 40 -- go test ./...; wc -l go.mod", "refuse"},
	{"background setup, then one command", "cd ~/Documents/VCS/GIT/localhost/go-gitsafe-gitsafe; brief -n 40 -- go test ./...", "allow"},
}

// durableFile and durableLog are shared by the bgstatus rows and by their
// foreground control, so the two tables cannot drift apart into asking about
// different commands.
const (
	durableFile = "~/Documents/VCS/GIT/localhost/logs/sweep.txt"
	durableLog  = "mutsweep -dir . -- go test ./... > " + durableFile + " 2>&1"
)

// testCase is one row of either table, with how the command is started.
type testCase struct {
	name, cmd, want string
	bg              bool
}

// allCases is the foreground table, then the background one.
func allCases() []testCase {
	var out []testCase
	for _, c := range corpus {
		out = append(out, testCase{c.name, c.cmd, c.want, false})
	}
	for _, c := range backgroundCorpus {
		out = append(out, testCase{c.name, c.cmd, c.want, true})
	}
	return out
}

// Split so that writing this file is not itself a forbidden command — the
// guard reads the text of what runs, and a literal here would be one.
var (
	// tick is the backtick, built rather than typed: this file's own text is
	// read by the guard in the hook test below, and a literal one here would be
	// the very thing literaltick refuses.
	tick     = "`"
	ghp      = "gh" + "p_0123456789abcdefghijklmnopqrstuvwxyz"
	glpat    = "glpat-" + "0123456789abcdefghij"
	bare     = "AABF3JGZDX3P5PMEXLND6TS6FCWO6"
	gitPush  = "git" + " push origin main"
	ghMerge  = "gh" + " pr merge 42"
	wantHook = "guard-bash"
)

// run builds the command and drives it through the adapter, so the tests reach
// the argument handling a person gets, single-dash spellings included.
func run(args []string, stdout, stderr io.Writer) int {
	cmd := RootCmd()
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	return cliflags.Run(cmd, args)
}

// RootCmd returns the command, for tests to drive with SetArgs/SetOut/SetErr.
func RootCmd() *cobra.Command {
	var install bool
	var settings, hooksDir, from string
	var git bool
	c := &cobra.Command{
		Use:   "hookcheck [flags]",
		Short: "Check that the Bash guard hooks in the settings refuse what they must (-git: the git hooks)",
		Long: "Check that the Bash guard hooks in the settings refuse what they must.\n\n" +
			"With -git, judge the ACTIVE git hooks (pre-push, post-checkout) by what they answer: " +
			"each row asks the hook a question and compares its refusal with the one expected.\n\n" +
			"Exit 0: every row right and the hook is the source's build. Exit 1: a row wrong, " +
			"or a hook that cannot run. Exit 3: every row right but the build is not known to be " +
			"current: the rows only separate builds whose rules differ, so they cannot tell " +
			"identical-rule builds apart.\n\n" +
			"\"Is it behind the latest release?\" is NOT answered here, on purpose: " +
			"`staletools -releases` answers it, and already marks the hook git runs. " +
			"hookcheck -git does not duplicate it.",
		// Operands were never read and still are not: they are ignored, as before.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if git {
				if code := checkGit(install, hooksDir, from, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
					return cliflags.Status(code)
				}
				return nil
			}
			if code := check(install, settings, cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return cliflags.Status(code)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&install, "install", false, "wire "+wantHook+" into the settings, backing them up first, then report")
	c.Flags().StringVar(&settings, "settings", "", "the settings file to read (default ~/.claude/settings.json)")
	c.Flags().BoolVar(&git, "git", false, "judge the ACTIVE git hooks (pre-push, post-checkout) by what they answer; with -install, recopy the ones that answer wrongly")
	c.Flags().StringVar(&hooksDir, "hooks-dir", "", "with -git: the hooks directory (default: global core.hooksPath)")
	c.Flags().StringVar(&from, "from", "", "with -git -install: the directory holding the current git-pre-push-guard and git-post-checkout-guard (default: PATH)")
	return c
}

func check(doInstall bool, settingsFile string, stdout, stderr io.Writer) int {
	install, settings := &doInstall, &settingsFile
	path := *settings
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintln(stderr, "hookcheck:", err)
			return 1
		}
		path = filepath.Join(home, ".claude", "settings.json")
	}

	if *install {
		if err := wire(path); err != nil {
			fmt.Fprintln(stderr, "hookcheck:", err)
			return 1
		}
	}

	hooks, err := bashHooks(path)
	if err != nil {
		fmt.Fprintln(stderr, "hookcheck:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s names %d PreToolUse hook(s) for Bash\n", path, len(hooks))
	// Nothing wired is not a pass. It is the state this exists to make
	// visible, and it reads exactly like a clean report if nobody says so.
	if len(hooks) == 0 {
		fmt.Fprintf(stderr, "hookcheck: no Bash guard is wired — `hookcheck -install` writes one\n")
		return 1
	}
	return report(hooks, stdout, stderr)
}

func report(hooks []string, stdout, stderr io.Writer) int {
	wrong := map[string]int{}
	fmt.Fprintf(stdout, "\n%-32s %-8s", "case", "want")
	for _, h := range hooks {
		fmt.Fprintf(stdout, " %-14s", short(h))
	}
	fmt.Fprintln(stdout)
	cases := allCases()
	for _, c := range cases {
		fmt.Fprintf(stdout, "%-32s %-8s", c.name, c.want)
		for _, h := range hooks {
			got := ask(h, c.cmd, c.bg)
			mark := ""
			if got != c.want {
				wrong[h]++
				mark = " ←"
			}
			fmt.Fprintf(stdout, " %-14s", got+mark)
		}
		fmt.Fprintln(stdout)
	}
	fmt.Fprintln(stdout)
	code := 0
	for _, h := range hooks {
		if n := wrong[h]; n > 0 {
			fmt.Fprintf(stderr, "%s is wrong on %d of %d\n", h, n, len(cases))
			code = 1
			continue
		}
		fmt.Fprintf(stdout, "%s is right on all %d\n", h, len(cases))
	}
	return code
}

// ask runs one hook with one payload and reads its answer.
//
// A hook that says nothing is allowing: that is the harness's own rule, and a
// hook which crashes therefore reads as "allow" here exactly as it would in
// production. Reporting it as anything else would describe a machine other
// than this one.
func ask(hook, cmd string, background bool) string {
	// Marshal cannot fail on a map of strings and a bool, so its error is not
	// handled: a branch no input reaches is a guard nothing can hold.
	payload, _ := json.Marshal(map[string]any{
		"tool_name":  "Bash",
		"tool_input": map[string]any{"command": cmd, "run_in_background": background},
	})
	c := execCommand("/bin/sh", "-c", hook)
	c.Stdin = strings.NewReader(string(payload))
	out, _ := c.Output()
	if strings.Contains(strings.ToLower(string(out)), `"deny"`) {
		return "refuse"
	}
	return "allow"
}

var execCommand = exec.Command

func short(hook string) string {
	f := strings.Fields(hook)
	if len(f) == 0 {
		return hook
	}
	return filepath.Base(f[0])
}

// settingsDoc is read and written as a generic document, so every key this
// command does not know about survives the round trip.
type settingsDoc map[string]any

func bashHooks(path string) ([]string, error) {
	doc, err := load(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matchers(doc) {
		if s, _ := m["matcher"].(string); s != "Bash" {
			continue
		}
		hs, _ := m["hooks"].([]any)
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); cmd != "" {
				out = append(out, cmd)
			}
		}
	}
	return out, nil
}

func matchers(doc settingsDoc) []map[string]any {
	hooks, _ := doc["hooks"].(map[string]any)
	pre, _ := hooks["PreToolUse"].([]any)
	var out []map[string]any
	for _, m := range pre {
		if mm, ok := m.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func load(path string) (settingsDoc, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settingsDoc{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc settingsDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return doc, nil
}

// wire adds the guard to the settings if it is not already there, keeping
// every other key. It is idempotent, and it never removes a hook it does not
// recognise: a guard somebody else added is not this command's to judge.
func wire(path string) error {
	doc, err := load(path)
	if err != nil {
		return err
	}
	for _, m := range matchers(doc) {
		if s, _ := m["matcher"].(string); s != "Bash" {
			continue
		}
		hs, _ := m["hooks"].([]any)
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); short(cmd) == wantHook {
				return nil // already wired
			}
		}
		m["hooks"] = append(hs, map[string]any{
			"type": "command", "command": wantHook, "timeout": 10,
		})
		return save(path, doc)
	}
	// No Bash matcher at all: make one, keeping any others.
	hooks, _ := doc["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
		doc["hooks"] = hooks
	}
	pre, _ := hooks["PreToolUse"].([]any)
	hooks["PreToolUse"] = append(pre, map[string]any{
		"matcher": "Bash",
		"hooks": []any{map[string]any{
			"type": "command", "command": wantHook, "timeout": 10,
		}},
	})
	return save(path, doc)
}

// save writes the document back, after copying what was there beside it. The
// settings are not under version control on this machine — the two
// hand-made .bak files next to them are the evidence — so the copy is the only
// way back.
func save(path string, doc settingsDoc) error {
	if b, err := os.ReadFile(path); err == nil {
		bak := path + ".bak-" + timeNow().Format("20060102-150405")
		if err := os.WriteFile(bak, b, 0o600); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

var timeNow = time.Now
