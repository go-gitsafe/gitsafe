# gitsafe — guards that do not rely on remembering

Two things went wrong on one machine, and neither was fixed by resolving to be
careful.

A token was written into a push URL, and git echoed it back. Twice. It had to be
revoked and reissued both times.

A tested, green change went straight onto `main` — no branch, no pull request,
no checks run against it, read by nobody.

Documentation asks. A hook refuses. These are the tools that refuse.

## `ghrelease` — merge, tag and release as one thing

    ghrelease [-wait-main 30m] [-no-main-ci] [--wait-sumdb 45m | --no-sumdb WHY] [-notes-file F] [owner/repo] <pr-number> <tag>
    ghrelease -release-only [-notes-file F] [owner/repo] <tag>

**It waits for the checksum database after the release** (go-fleettools/fleettools#515, the logic being package `sumdb`, which also fixes go-fleettools/fleettools#522). A fresh tag is published at once, but sum.golang.org learns of it only when somebody asks, and until then a consumer's `go get` of the tag fails with a 404 from the database. After the release (and the optional backfill) ghrelease asks as a consumer does, with the real `go` command in a throwaway module (never your module cache, never your `go.mod`), for the module path derived from the repository and the tag (`github.com/<owner>/<repo>[/<dir>][/vN]`), for at most `--wait-sumdb` (default `45m`, in (0, 24h], refused before anything is tagged). Its answers, each with a status of its own:

- verified: exit 0;
- the environment opts out (`GOPRIVATE`/`GONOSUMDB` match, `GOSUMDB=off` or empty, or a `GOSUMDB` naming another database than sum.golang.org): an opt-out nobody typed, found BEFORE the merge, so it does not wait, is stamped in the release notes like `--no-sumdb`, says `released, NOT verified on sumdb (<variable>=<value>)` and exits **6**, never 0 (`--no-sumdb "<why>"` is the way to opt out on purpose, and exits 0);
- still absent at the deadline, or unread (network error, 5xx, a `go env` that changed between rounds, a `-modfile`/`-overlay`/`-insecure` in `GOFLAGS`): `released, NOT yet verified on sumdb`, exit **6**; the tag and the release stand, nothing is undone;
- the database and the proxy disagree (`SECURITY ERROR`): exit **7**.

`--no-sumdb "<why>"` skips the wait; the reason is required (empty or invisible characters are refused) and is stamped, in a code span, at the top of the release notes. `--dry-run` says what it would wait for and runs nothing. `--release-only` does not wait, and says so. Open issues (exit 1) never mask 6 or 7. An interrupt (^C) ends the wait as unread (6) and removes its scratch directory.

**It waits for CI on the default branch before tagging, since v0.31.0.** A tag marks a merged, *CI-green* commit, and the pull request's green checks do not prove that: on 2026-11-01 a random fuzz job turned go-llmflow/gateway's main red on a merge commit whose PR had been green, and the tag went onto that commit while its main run was still queued. Now, after the merge (and also when the pull request "is already merged") and before the tag:

- it lists the workflow runs whose `head_sha` is the merge commit on the base branch (REST "List workflow runs for a repository") and polls, with backoff, until every one is completed, for at most `-wait-main` (default `30m`);
- it tags only if every run concluded `success`; `skipped` and `neutral` are not failures, and it says so. Any other conclusion (failure, cancelled, timed out...) means **no tag**: it prints the failing run URLs and exits 1 (the pull request is merged; main is not green);
- a job **no runner acquired** is not a red CI (go-fleettools/fleettools#363; go-zpkg/zpkb#627, 2026-12-17): when every non-green job of the failed runs is `completed`, `cancelled`, with **zero steps** and no `runner_id` / `runner_name` (REST "List jobs for a workflow run"), ghrelease names each job and run as `NOT ACQUIRED`, asks GitHub to re-run the failed jobs **once** (REST "Re-run failed jobs from a workflow run"), and waits for the new attempt inside the same `-wait-main` bound. A NOT ACQUIRED after that one re-run was spent refuses with `NOT ACQUIRED again` (no further run). A cancelled job that has a step or a runner, or any real failure beside it, refuses as above with no re-run. Under `--waive` no re-run is made: the waiver is the road chosen;
- if no run appears within 2 minutes (no CI on push to main) it refuses, unless `-no-main-ci` says that repository has none on purpose;
- `-wait-main 0` disables the wait and prints a warning that the tag may mark a red commit;
- it stops under the API budget margin like the rest of the tool, and a refused answer (403 secondary limit included) ends the wait with its reason; `-release-only` is unchanged.

**It refuses to MERGE when the REST budget cannot cover the whole job.** On 2026-11-27/28 go-tex/engine #956, #957 and #958 each merged, then stopped in the main-CI watch (`the REST budget is down to 976 (margin 1000)`) and left a merged, untagged commit until the quota reset. Before a **fresh** merge it now reads `GET /rate_limit` (which GitHub documents as *not* counted against the REST limit) and needs the core `remaining` to be at least: margin 1000 + 25 (ghmerge) + the polls over `-wait-main` (one run listing per poll, the watch's own backoff schedule replayed; 0 with `-wait-main 0`) + 10 (tag, release) + what the rest of the fleet spends meanwhile. The quota is per user and shared with every session and Renovate, so that last term matters: it is this window's rate so far (`used` over the time since the window opened, read as at least 10 minutes) times the part of the job (the wait plus a minute) that falls before the reset, after which the quota refills. It is an estimate; the in-watch guard stays the backstop. Below the need it exits 1, says **this run merged nothing**, prints remaining vs needed with each term and the reset in local time, and says to re-run after it. The release backfill is not counted: it runs after the release and its failure does not change the exit status, so it cannot strand a merge. `-dry-run` prints the same verdict, also when it cannot read whether the pull request is merged. A `/rate_limit` answer missing `remaining`, `used` or `reset`, or reporting a negative value, counts as unread. A pull request that is **already merged** skips the preflight: the resume spends none of what it guards. If `/rate_limit` cannot be read the run **proceeds, loudly** (`the REST budget was NOT checked`): the in-watch guard still stops a run that is really short, and refusing on an unread status would block every release on one transient error.

**`--waive` / `--evidence` / `--main-evidence`: a check that never started.** When GitHub's hosted runners have no capacity a job ends cancelled with no runner and no step (see `ghmerge`'s section for the rule and its four conditions). `ghrelease --waive "<check>" --evidence <PR comment URL> [--main-evidence <PR comment URL>] ...` passes `--waive`/`--evidence` to `ghmerge` (which must be a version that has them) and applies **the same rule again to the merge commit** for the wait on the default branch: each non-green job of each failed run must be named by `--waive`, must never have started, and the evidence must contain the **merge commit's** full SHA, so a second local run on that commit is needed and `--main-evidence` carries its comment URL (a comment on the same pull request, written by you). Without it, `ghrelease` merges, **refuses to tag**, and prints exactly what is missing (the commit, the PR to comment on, the flag to rerun with); the rerun skips the merge ("already merged") and tags. On acceptance it posts a stamp on the pull request before the tag. A failure that is not a never-started job still refuses as before.

**It refuses a tag that is not above the repository's highest release, since v0.33.0.** On 2026-11-02 `ghrelease go-llmflow/bench 17 v0.7.1` ran while v0.9.0 existed: GitHub made v0.7.1 Latest, `go install ...@latest` kept resolving to v0.9.0 and the new code was unreachable. Before merging it lists the repository's `v*` tags (REST "List matching references") and orders them numerically per semver.org (pre-releases and non-semver tags are ignored; GitHub's Latest never points at a pre-release). A lower or equal tag exits 1 and prints the highest release with the next PATCH, MINOR and MAJOR. A tag that is not exactly `vMAJOR.MINOR.PATCH` is refused. `-allow-lower` is for a deliberate backport on a release branch: it tags, and the release is created with `make_latest: false`, so a backport never becomes Latest.

**A tag that already exists is refused, and the refusal says WHAT IT POINTS AT.** It is asked before the merge, so finding out afterwards cannot leave a merged pull request with no release. Since v0.53.0 the refusal adds a line: `ghrelease: v0.126.0 → 0510232 viaonly: the rule broken at an EXIT (#314)` — the abbreviated commit and the first line of its message, resolved through the tag object when the tag is annotated. It exists because a version LIST says that a number is taken and never by what: on 2026-11-15 `go list -m -versions` answered `… v0.125.0 v0.126.0`, and the conclusion drawn from it — who had taken v0.126.0, and that their work had no tag of its own — was wrong, since v0.126.0 was exactly that work's own marker. One `git log -1 v0.126.0` would have said so, and nothing asked, because the refusal that named the tag said nothing about it. The reading therefore goes **into** the refusal, where the operator is choosing a version, rather than into a line printed after the decision. ⛔ Every read after the ref's 200 is description and may fail: a commit that cannot be read is named as unreadable and the refusal stands unchanged (`-release-only` prints the same line on the other polarity, since which commit an existing tag marks is the fact it acts on). Sibling of #41, which made the dry run name the commit it would tag.

**A nested Go module's tag, `<dir>/vX.Y.Z` (gitsafe#90, #62).** The Go Modules Reference, "Mapping versions to commits" (go.dev/ref/mod#vcs-version), says a module defined in a subdirectory has tags prefixed with that subdirectory and a slash: `github.com/o/r/media` at v0.2.0 is `media/v0.2.0`. `ghrelease o/r 7 media/v0.2.0` accepts it, and after the merge, at the **merge commit**, reads `media/go.mod` and refuses (merged, nothing tagged, naming what it found) unless its module path ends in `/media` (tag major 0 or 1) or in `/media/vN` with N equal to the tag's major (N at least 2; the go.mod may also be at `media/vN/go.mod`). No `go.mod`, the root module's path, another directory's path, or a major that disagrees with the suffix are all refused. Ordering and "not above the highest release" compare against the existing `media/v*` tags only, never the root module's; the release is created with `make_latest: false` (the repository's Latest stays the root module's) unless `--make-latest`, and its generated notes are cut against the module's own previous tag. `-release-only` accepts nested tags the same way, and backfill treats root and nested tags as separate lines. A tag is never moved, main CI is awaited at the merge commit and the token is read from a file, as for any tag.

**`--replace-target`: a nested module that declares another module's path.** A module consumed only through `replace github.com/spf13/cobra => github.com/o/r/dropin/cobra vX` has a `go.mod` that declares the REPLACED path (go.dev/ref/mod#go-mod-file-replace), so it can never end in `/dropin/cobra`, and the rule above refuses its tag `dropin/cobra/v0.7.0`. With `--replace-target` the tag is accepted: `dropin/cobra/go.mod` must still exist at the merge commit and the tag's major must still agree with the declared path's suffix. The wait for the checksum database still asks for the path the zip is served under, `github.com/o/r/dropin/cobra`, never the declared one. The command prints the declared path and the release notes carry `Module served at github.com/o/r/dropin/cobra, declares github.com/spf13/cobra (a replace target; ghrelease --replace-target).` The flag is refused on a tag whose declared path does end in `/<dir>` and on a root tag, so it cannot become a habit. `ghmerge`'s release gate reads a declared path only for its major line, so it needed no change.

Since v0.18.0 it also creates the **GitHub release** of the tag (REST "Create
a release"): with `-notes-file` as its body, otherwise with GitHub's notes
generated from the pull requests merged since the previous tag, marked Latest
only when it is the newest version (`make_latest: legacy`). Until then it only
pushed the git ref, and three tags of 2026-10-26 had no release (#59). If the
release fails after the tag was pushed, it exits 1 saying **"tag created,
release missing"** and prints the resume: `-release-only` creates the release
of an existing tag, and never creates, moves or deletes a tag.

**Catching up, since v0.19.0.** The older tags have no release either: 304 of 425 in four organisations on 2026-10-26.

- **Per repository, gradually.** Each run that releases a new tag also creates the missing releases of the same repository's older tags. It goes oldest first, at most `-backfill-max` (default 20) per run; `-no-backfill` turns this off. Such a release:
  - never takes the Latest badge (`make_latest: false`);
  - never moves a tag;
  - says what it is: "Release backfilled on <date>; tag created <date>", then the commits since the previous tag.
- **Recent tags across the fleet.** `ghrelease backfill -since 14d [-dry-run] [-orgs a,b]` handles the tags created within the window. It reads the repository list from fleetfind's inventory, keeps only the repositories pushed within the window, and makes one GraphQL call per repository for its tags and releases.

**API budget.** The budget is shared with the fleet's Renovate runners. It is read from the answers themselves: `rateLimit` in GraphQL, `X-RateLimit-Remaining` in REST. The run stops when either drops below `-margin` (default 1000), and reports the calls it made.

Merging and tagging were two commands, and three times in one day the tag
landed on a commit that did not contain the merge. Every time the shape was the
same:

    ghmerge 21 | tail -2 && git tag v0.12.0 origin/main && gitpush origin v0.12.0

`ghmerge` refuses correctly and exits non-zero. The PIPE throws that away: a
pipeline's status is its LAST command's, and `tail` always succeeds. So the
refusal printed, the chain carried on, and a version tag was published pointing
at a `main` that did not have the fix in it. A published tag cannot be moved --
the module proxy has it -- so each mistake cost a version number permanently.

A rule against this did not work. It was written down and broken three times in
one day. So the two steps became one command, with one exit status and nothing
between them to drop it.

It tags the pull request's **merge commit**, by hash, never a branch name:
tagging `origin/main` is what went wrong, and a merge commit cannot be the wrong
one. It refuses a tag that already exists, and it checks that BEFORE merging, so
a refusal never leaves a merged pull request with no release. It runs `ghmerge`
rather than copying its rules, because two answers to "may this be merged" is
how one of them ends up wrong.

**The commit it tags is verified to be the pull request's own.** On 2026-11-29
`ghrelease go-fleettools/fleettools 500 v0.196.0` merged #500 and tagged the merge
commit of #502, which a peer had merged a moment before: the tag was taken from
`merge_commit_sha` of the pull request and nothing asked whose commit that was.
Now, before the wait on main and the tag, the commit must be one the pull request
produced: GitHub lists it among the pull requests of the commit
(`GET /repos/{o}/{r}/commits/{sha}/pulls`) or its message names `(#N)` /
`Merge pull request #N`. Otherwise the pull request is read again (4 reads, 2 s,
4 s, 6 s apart), and then `ghrelease` refuses: merged, nothing tagged, naming the
commit and the pull requests it belongs to. An unreadable answer refuses too.

**A pull request that reads "not merged" right after its merge is read again.**
The `pulls` read that follows the merge is eventually consistent: on 2026-12-16 it
said `merged:false` for a pull request that read merged 30 s later. After the merge,
`ghrelease` reads it up to 4 times in all (3 re-reads), waiting 2, 4 and 6 s (12 s in all). It still
fails closed: if every read says not merged, nothing is tagged and the exit status is
1, and the message asks you to rerun the same `ghrelease` command, which resumes the
work.

### A fourth time, in a new spelling — and what the dry run says now

On 2026-10-10 it happened again, without a pipe:

    ghmerge go-gitsafe/gitsafe 40                   # merged, 8/8 green
    SHA=$(gh api repos/.../commits/main --jq .sha)  # a MOVING ref
    gh api -X POST .../git/refs -f sha="$SHA"

A peer merged another pull request between the verification and the tag, so
`v0.6.1` landed on a commit whose checks were still running. It happened to be
green. `commits/main` is just another name for "tagging a branch".

**This command already handled that case.** `ghmerge` prints "is already merged"
and exits **0** on a merged pull request, so `ghrelease <repo> <pr> <tag>` would
have tagged `#40`'s own merge commit. What sent someone around it was the dry
run's wording: it said "would merge X, then tag its merge commit TAG" whatever
the state, which reads as "will try to merge" for something already merged.

So the dry run now **names the commit it would tag**:

    $ ghrelease -dry-run go-gitsafe/gitsafe 40 v0.6.2
    go-gitsafe/gitsafe#40 is already merged; would tag v0.6.2 at 31b41b45, its merge commit

    $ ghrelease -dry-run go-gitsafe/gitsafe 41 v0.6.2
    would merge go-gitsafe/gitsafe#41, then tag v0.6.2 at the merge commit that produces — it does not exist yet

That is the step that was missing: a hash a person can compare with the one whose
checks they watched. When it cannot read the pull request it says so on stderr and
still exits 0 — refusing there would make `-dry-run` useless exactly when someone
is being careful.

### `--waive` / `--evidence`: a check that never started

GitHub's hosted macOS arm64 runners can have no capacity: the job ends
"cancelled" or "failure" after about 15 minutes with zero steps run and the
annotation "The job was not acquired by Runner of type hosted even after
multiple attempts". Nothing about the code was judged, yet every red check
blocks the merge. A person who ran the tests locally on that platform may say
so, narrowly and on the record:

    ghmerge --waive "test (macos-latest)" \
            --evidence https://github.com/o/r/pull/7#issuecomment-123 o/r 7

`--waive` is repeatable and `--evidence` is required with it (no default). The
waiver is accepted only if all four hold; otherwise it refuses, before any write,
naming the condition:

- **(a)** a check of that name exists on the commit being judged;
- **(b)** its job never started. Read from REST "Get a job for a workflow run"
  (the check run's id is the job id): `runner_id` and `runner_name` are null
  (no runner was ever assigned) **and** no step has a start time or a
  success/failure conclusion. A check that ran and failed is never waivable;
  a job still running or already green is refused too;
- **(c)** every *other* check and status is green, by the ordinary gate;
- **(d)** the evidence URL is a comment on **this** pull request, written by the
  authenticated user, containing the full 40-hex SHA of the commit judged. A
  local run at another commit proves nothing about this one.

On acceptance it posts a stamp comment on the pull request, then merges:
`Merged with 'test (macos-latest)' waived: no runner acquired; evidence <url>
(local run at <sha>)`. If the merge then fails, a second comment says so. The
waiver is never silent. The "never started" test reads structure (runner and
steps), not the annotation text, which is for people and can be reworded; it was
checked against GitHub's published schema, and not yet against a live
unacquired job.

### macOS is required when the module has darwin-specific code

`ghmerge`, and `ghrelease` on the default branch, make the macOS requirement
depend on the module (package `darwingate`, read from GitHub at the commit being
judged, for a repository with a `go.mod` at its root).

A module is **darwin-specific** when some source file of it (`.go`, assembly,
C, C++, Fortran, SWIG, `.syso`, headers; `vendor/`, `testdata/`, nested modules
and `.`/`_` prefixed names excluded)

- is matched for `GOOS` `darwin` or `ios` but not for at least one other `GOOS`,
  as `go/build`'s `Context.MatchFile` answers it under any subset of the file's
  custom build tags (file name suffixes, `//go:build` and `// +build`; so
  `_unix.go`, `//go:build unix` and `!windows` count: they have hidden code that
  behaves differently on darwin), or has more than 10 custom tags, whose subsets
  are not all tried, or
- is Objective-C (`.m`, `.mm`), or
- is not Go and names `__APPLE__`, `__APPLE_CC__`, `__MACH__`,
  `__ENVIRONMENT_`, `TARGET_OS_`, `GOOS_darwin` or `GOOS_ios` (lines continued
  by a backslash are joined first; `.syso` content is not read), or
- has, in its `import "C"` preamble, a `#cgo darwin` or `#cgo ios` directive or
  one of those names.

A symlink with a source extension counts too. A `runtime.GOOS` check in a
portable file is outside the rule.

**Includes are followed.** Every quoted include (`#include "x"`, `#import "x"`,
`#include_next "x"`) of such a source or preamble is looked for beside the
including file, read whatever its extension or directory (`testdata/` and `_`
ones too), checked and searched for the same names (Objective-C by its
extension), and its own includes followed, 16 deep at most. The module counts as
darwin-specific, and the reason names the file, when an include is not a file of
the module (missing, above its root, absolute, or in a nested module), crosses a
symlink, is computed by a macro, or is deeper than that. A header found only
through `-I` is therefore "not a file of the module". Exempt when the module has
no such file: `_cgo_export.h`, and for assembly and headers `textflag.h`,
`funcdata.h`, `go_asm.h`, `asm_amd64.h`, `asm_ppc64x.h`, `asm_riscv64.h`.
**Angle-bracket includes** name system headers and are left alone, even when
`-I` would resolve them inside the module. SWIG's `%include` and names built by
`##` pasting are not followed either.

- **Darwin-specific:** a macOS job (a job with a `macos...` runner label) must
  have completed with success on the head. A missing, never-started or
  cancelled one refuses, unless `--waive`/`--evidence` above accepts it. A
  repository with no macOS job at all has nothing to waive: add a lane.
- **Not darwin-specific:** no macOS requirement. A macOS job that no runner
  acquired (no step run) does not block, provided something else succeeded. A
  macOS job that ran and failed still blocks.

A tree or an archive that cannot be read whole is UNREAD (`ghmerge` exit 5), or
"required" (`ghrelease`'s wait on the default branch): never "portable".

Sources: [go/build](https://pkg.go.dev/go/build) (`MatchFile`, build
constraints, the `unix` tag),
[go/build/constraint](https://pkg.go.dev/go/build/constraint),
[cmd/cgo](https://pkg.go.dev/cmd/cgo) (`#cgo` directives).

### The issues gate: no pull request lands over a silently open issue

A pull request that says "see #12" leaves #12 open when it lands, and nobody is
told. `ghmerge` therefore reads the pull request body **before any write**:

1. It finds every `#N` and `owner/repo#N` (code spans, fenced blocks, HTML
   comments and URLs are ignored; an issue URL after a keyword counts) and asks
   GitHub for each with ONE `GET /repos/{r}/issues/{n}`. Pull requests, closed
   issues and numbers that are no issue (404) are ignored. More than 50 distinct
   references is refused: the body is untrusted and the budget is shared.
2. Each open issue must be preceded, on the same line, by a closing keyword
   (`close`, `closes`, `closed`, `fix`, `fixes`, `fixed`, `resolve`, `resolves`,
   `resolved`) or by `Refs` (case-insensitive: stays open on purpose). Like
   GitHub, a closing keyword covers ONE reference (`Closes #1, #2` closes only
   #1); `Refs #1, #2 and #3` covers all three, because it is the safe one.
3. A bare mention is refused, naming each issue and both accepted forms:

       ghmerge: refusing to merge o/r#5 — the pull request body mentions open
       issue(s) o/r#7 without saying what happens to them. Write `Closes o/r#7`
       (or Fixes/Resolves) if this pull request finishes it, or `Refs o/r#7` if
       it stays open on purpose; or merge anyway with --issues-waiver
       "<reason>", which is recorded as a comment

4. `--issues-waiver "<reason>"` merges anyway and posts `issues gate waived:
   <reason>` on the pull request BEFORE the merge. There is no default; an empty
   reason is refused (exit 2); a stamp that cannot be posted refuses the merge.
5. After the merge every issue closed by keyword is read back. If GitHub did not
   close it (another repository, a base branch that is not the default, a missing
   permission) `ghmerge` comments `Closed by <owner/repo>#<PR> (merge <sha12>)`
   and closes it, and says so. If it cannot, it exits **3** naming the issue: the
   merge happened. `ghrelease` passes `--issues-waiver` and `--commit-message` through,
   still tags a merged pull request on exit 3, and then exits 1.

**A closing keyword aimed at ANOTHER repository is refused, by `prbody --repo O/R`
and by `ghmerge`.** GitHub closes the item when the text reaches the default
branch, and it reads the pull request body AND every commit message, which a
squash merge carries over: a `(fix: owner/other#N)` meant as a mere reference
closed an unrelated item once from a body, and once more from a quotation in a
commit message while the body was clean. Every keyword above, in any case, with
or without a colon or a leading `(`, followed by an `owner/repo#N` (or an issue
URL) of a repository other than the own one is exit 1. `prbody` judges the body;
`ghmerge` judges the title, the body and each commit message (up to 250 commits)
before any write. The RAW text is read: code spans, fences and comments are NOT
excluded, because the GitHub page on linking keywords does not say they protect
and a quotation closed an item. Write `Refs owner/repo#N` (or `see`) for a mere
reference. For the rare real cross-repository close, put `cross-repo close
intended` on the same line; step 5 then still applies to it. Same-repository
`Closes #N` / `Closes owner/same#N` stay allowed, and without `--repo` `prbody`
judges nothing.

#### Closing keywords that say the opposite

GitHub closes an issue when a closing keyword stands in front of its reference,
and it ignores negation: "this does not fix #17" closes #17. It also reads the
pull request body AND every commit message, so a commit saying `Closes #122`
closes it although the body says `Refs #122`. `ghmerge` (and so `ghrelease`,
which runs it) reads the title, the body and EVERY commit message (all pages;
the count must match the pull request's) before any write and refuses, for the
same issue, when

- a closing keyword is negated by its own sentence (`not`, `n't`, `cannot`,
  `never`, `no longer`, `nothing`, `none`, `neither`, within three words before
  the keyword, and "does not, however, fix"; "not only/just fixes" is not a
  negation). The negation is read across the lines of one paragraph or list
  item (a wrapped line), not across a blank line, a heading or the next list
  item. A line above that holds a complete clause of its own ("Does not change
  the API" then "Fixes #5") is ordinary prose and is not read as a negation of
  the keyword below. So are a label clause ("Breaking changes: none",
  "Docs: none", "Migration: not needed" then "Closes #5") and a short line that
  opens with `not` ("Not breaking", "- [ ] Not breaking", "Tests: not run" then
  "Closes #5"); only `:` ends a label, so "Breaking changes - none" then "Closes #5" is
  refused (a dash also joins ordinary sentences: "We tried - nothing" then
  "fixes #5" is a denial). Only `not`
  opens such a clause: "Never properly" or "Nothing here" then "fixes #5" is
  read. A negation at the
  end of the line, or one hedge word from it ("does not really" then
  "fix #5"; "not yet"), is read, and so is a bare `not` after a label
  ("Docs: not" then "fix #5"). No-break and other Unicode spaces,
  tags around the word (`<b>not</b>`) and `doesnt`/`dont`/`didnt`/`isnt`/`wont`
  are read; or
- one text closes the issue and another text, or another line, says `Refs` or
  that it stays open (`is still open`, `stays/remains open`, `not closed`,
  `keeps/leaves #N open`) -- EXCEPT that an earlier commit saying `Refs #N`
  while the title or body closes it passes: that is the normal life of a
  branch, the close is meant, and it is listed in "the merge will close" (and,
  the title or body closing it, two commits that disagree pass too). The
  opposite stays refused: a commit closes and the title or body SAYS it stays
  open (`Refs #N`, "#N stays open": the incident), and so does a commit against
  a commit when the title and body do not close it.

NOT refused, said plainly: a commit closing an issue that the title and the body
do not mention, or only mention bare (`#N`). It is as often an intended close
as an accident; the success report lists it. Measured on 180 merged pull
requests, the stricter rule (refuse it) added two refusals beyond the three
real contradictions, both a commit QUOTING a keyword, so it was not adopted.
`go-gitsafe/gitsafe#119` asks for more than this check does (`--closes
<set|none>`, and the union of body, commits and squash message), and is only
partly covered.

Still missed by the negation reader: four or more words between the negation
and the keyword, "no commit closes", a denial that follows the reference
("fix #3 is not intended"), a question or a conditional, another language, a
negation split by an aside (`not, in fact, fix`, `not (yet) fix`), a negation
before a backslash line break, `fails to fix`, and a whole negated clause on the
line above that does reflow into the keyword's sentence (the line-above rule
reads a complete clause as prose, so "It does not really need to\nfix #5" is
missed), and a label clause that is longer than `none` ("Docs: none apparently"
then "Fixes #5" is read as prose, not refused). The cost of the `Label: none`
rule is that a label word does not have to be a template label: "Summary: none"
then "fix #5" and "Result: nothing" then "closes #5" pass. The measurement on 180 merged
pull requests (60 each of go-gitsafe/gitsafe, go-fleettools/fleettools and
go-fft/fft) refuses 3, all the incident shape, and none for a negation.
Where it is in doubt whether GitHub reads a keyword, the keyword is read: a
code fence or HTML comment that is never closed hides nothing (GitHub's docs
are silent on code, so that code is ignored is an assumption).

The refusal names the issue, the source (the body, or `commit <sha7>`), the
sentence and the way out: make the texts agree. For a commit message the way
out that needs no force push is `--commit-message <text>` (squash only): the
squash commit then carries THAT text, and the check judges the title, the body
and that text instead of the commits' messages. The body is always judged: GitHub
links an issue from the pull request's own description ("in the pull request's
description or in a commit message", GitHub Docs, "Linking a pull request to an
issue"), whatever the squash message says, so `--commit-message` never clears a
keyword that the title or body negates or closes. The request sends the title
(`<title> (#N)`) and `commit_message` with `merge_method: squash`. That GitHub
reads only the commits that land on the default branch is inferred from its
documented behaviour, not verified here. The check has no waiver: it is not
`--issues-waiver`'s to override.

An unreadable or incomplete body or commit list is UNREAD: exit **5**
(`reviewgate.ExitUnread`), never a pass. So is a pull request that does not say
how many commits it has, and one with more than 250 (GitHub lists at most 250);
with `--commit-message` the commits are replaced, not read, and neither
matters. That is a relaxation, said plainly: on that path a commit-listing
error or a count mismatch is no longer refused (the version before read the
commits first and refused both, whatever the message). Every gate (this one and the cross-repository one) reads the same
list: the title, the body and, with `--commit-message`, that message instead of
the commits. On success `ghmerge` prints the issues
the merge will close, by keyword and source. A plain `Closes #N` passes without
any flag.

**Known limit.** A roadmap line that is not negated but is no promise either
("the next release, which closes #14") cannot be told from a real close, and is
treated as one: it is listed in "the merge will close", so read that line.
Negation is found by words, not understood: a sentence that denies a close in
another way (a question, a conditional, another language) is not seen.

An already-merged pull request is not re-gated. The parser is `issuegate`,
fuzzed in CI (`FuzzParse`, `FuzzStripCodeSpansKeepsEveryLineBreak`,
`FuzzClosings`).

#### A code span may wrap a line break, and v0.59.0 is where it started to

"Code spans are ignored" above was written for spans that fit on one line.
CommonMark lets an inline code span contain a line ending, and until v0.59.0 the
pattern here was `` "`[^`\n]*`" ``, whose character class refused exactly that
newline — so both halves of a wrapped span were read as prose. Reflowing a
paragraph to 80 columns moves line endings into spans constantly, and invisibly:
the diff of a rewrapped paragraph does not show that a span now crosses a line.

Measured on three bodies differing only in where the line broke: spans on one
line excluded three backticked identifiers (1 reference); the **same three**, in
one span that wrapped, were all read as issues to dispose of, in a repository
that does not exist; and a wrapped span holding the only disposition had its
merely **quoted** `Closes` counted as a real one.

⛔ The third is the one with teeth. GitHub's own parser excludes a code span and
closes nothing, so the gate would have allowed a merge on a decision the forge
never carries out — leaving the issue open with a merged pull request pointing at
it, which is the state this gate exists to prevent. The gate and the forge
disagreeing about one body is the whole defect class.

Since v0.59.0 a backtick **run** opens a span that only a run of the same length
closes (that is how one writes a span containing a backtick, and RE2 has no
backreferences, so this is a scanner rather than a pattern). An unclosed run is
literal text, and a later run may still open a span. The line breaks a span
covered are **kept**: `Parse` splits on them and a keyword binds only within its
own line, so collapsing a wrapped span to one space would let a `Closes` at the
end of one line reach a reference on the next — the same defect one level down.
`FuzzStripCodeSpansKeepsEveryLineBreak` asserts that conservation in both
directions: none lost, and none invented either, since an invented break would
split a keyword from the reference it owns.

⚠ Callers pinning an older `gitsafe` keep the old reading, so a body written
against v0.59.0 is judged by whichever version the caller built with.

### The release gate: a Go change in a tagged module is merged with a tag, or not at all

`ghmerge` alone puts the code on `main` and leaves it invisible to `go get`:
the module proxy resolves `@latest` to the **highest semver tag** of the
repository ([Go modules reference, "Versions"](https://go.dev/ref/mod#versions)),
and a module version in a VCS repository is its tag
([§ "Mapping versions to commits"](https://go.dev/ref/mod#vcs-version)); an
untagged commit is only a pseudo-version, which nothing downstream picks while a
tag exists. It happened eight times (the last two on 2026-11-27, by sub-agents
told to "ghmerge, then ghrelease"), so the rule is a gate, not a note.

The question is asked **per module**. Each changed file belongs to the module of
the nearest `go.mod` above it, and a module's releases are the tags under its
own prefix: `vX.Y.Z` for the root module, `<dir>/vX.Y.Z` for a module in a
subdirectory (the reference's "Mapping versions to commits": "each tag name must
be prefixed with the module subdirectory, followed by a slash"), and `sub/v2.x.y`
for a module in the major version subdirectory `sub/v2`. A repository whose only
tags are `sub/v1.2.0` is a tagged module for `sub` and not for the root, so a
change under `sub/` is refused and one outside it is not. (The first version of
the gate read only the root `v*` tags and let a nested module's change through
when those were all the tags it had.)

`ghmerge OWNER/REPO N` **refuses before merging** when the pull request changes
a non-`_test.go` `.go` file, a `go.mod` or a `go.sum` (a rename out of one
counts) in a module that has at least one stable `vX.Y.Z` release. It names the
exact command, with the next PATCH computed by semver over **every** tag of that
module (GitHub's tag listing is not in semver order); `ghrelease` tags a
prefixed module (`ghrelease OWNER/REPO N <dir>/vX.Y.Z`, checked against the
`go.mod` at the merge commit). It tags one module per merge: when one pull
request changes several tagged modules, the refusal lists a command for each,
the others to run after the merge (`ghrelease` tags the merge commit of an
already merged pull request):

    ghmerge: refusing to merge go-numerics/special#106 — go-numerics/special is a
    tagged Go repository and this pull request changes Go code in it:
      - the root module (highest release v0.22.0): go.mod, x.go
    Merged without a tag, `go get` and the module proxy keep resolving @latest to
    the highest release and never see it (…).
    ghmerge: merge AND tag it in one command: ghrelease go-numerics/special 106 v0.22.1
    ghmerge: if a LATER pull request of a series carries the tag: ghmerge --no-release '<why>' go-numerics/special 106

What the gate cannot read is **not** "no Go change": a failed tag, file or tree
read, a file list shorter than the pull request's `changed_files`, or a
truncated tree (it cannot say which `go.mod` owns a file) refuses, naming the
cause. A module and its major version subdirectory that are both released
(`sub` and `sub/v2`) share the prefix `sub/`; the gate then names a version of
the highest line and `ghrelease` rejects a wrong one against the `go.mod` it
reads, so the escape below is the way through.
`--no-release '<why>'` merges anyway for a series whose later pull request
carries the tag; the reason is printed, there is no default and an empty one is
refused (exit 2). `ghrelease` passes it to the `ghmerge` it runs, since it is
the release; it needs a `ghmerge` of the same version or newer on `PATH`.

### `--wait`: a refusal that carries its own remedy

GitHub refuses a merge with a 403 that **names the instant the window reopens**.
`ghmerge` printed that instant and stopped, which left a person holding a clock:

    ghmerge: GitHub refused the merge: GitHub refused this (403) reporting the
    core budget exhausted until 11:03:45 […] The credential is fine

On 2026-11-01 that happened to two pull requests — 23 checks and 2 checks, every
one green — and three sessions on this machine did the waiting by hand that
night. So `--wait` spends a budget of patience on it instead:

    $ ghmerge --wait 30m go-xrkit/android 51
    go-xrkit/android#51: 23 check(s), 0 status(es), all green
    ghmerge: GitHub refused the merge: GitHub refused this (403) reporting the core
    budget exhausted until 11:03:45. […] The credential is fine
    ghmerge: waiting 2m15s, until 11:03:45, because that is what GitHub's own answer says
    ghmerge: GitHub refused the merge: … exhausted until 11:03:45. […]
    ghmerge: waiting 1m0s, until 11:04:45, because that is what GitHub's own answer says
    merged
    branch three-implementations-agree deleted

That transcript is the flag's first use, on the pull request that prompted it —
not an illustration. ⚠ And note the **second** refusal: GitHub refused again at
the very instant its own header named, with that same instant still in the
header. A reset in the past is how this actually behaves, which is why there is
a floor at all.

⛔ **It is opt-in, and it has to be.** Retrying a write GitHub refused is exactly
what its documentation warns about — *"continuing to make requests while you are
rate limited may result in the banning of your integration"* — and the hourly
budget is shared with every other session and every Renovate runner on the
account. So:

| | |
|---|---|
| no `--wait` | refuses at once, exactly as before |
| the wait | GitHub's own number: `Retry-After`, else `X-RateLimit-Reset` when `remaining: 0`, else the documented minute |
| on **GitHub's** clock | its `Date` header, not this host's. The reset is an absolute epoch second, so the *instant* is always right; only a **duration** taken from the wrong clock can be wrong, and a 403 here was once read as an hour's wait for exactly that reason |
| and bounded | a `Retry-After` or a reset beyond a day is **discarded**, not clamped. `time.Duration(n) * time.Second` overflows past ~292 years and an overflowed duration *wraps*: unbounded, `Retry-After: 10^18` resolved to a deadline in **1807** |
| never shorter | than the instant the refusal named — and when that instant has already **gone by**, GitHub's documented minute, because a stale clock must not become a hammering loop. Measured on the two merges above: the second 403 carried the *same* reset after it had passed |
| never longer | than `--wait`; a budget that cannot reach the deadline sleeps **not at all** and says so, rather than spending the wait and failing anyway |
| never at all | for a refusal waiting cannot fix: a dead credential, a 404 |

⚠ **`gh api rate_limit` cannot judge a refused request** — "there is not a way to
check the status of your secondary rate limit", and calling it can itself count
against that limit. The headers of the answer that was refused are the evidence,
which is why `ghauth.RetryAt` reads those and nothing else.

## What is here

| | |
|---|---|
| `git-pre-push-guard` | The **global** pre-push hook. Refuses a URL that carries a credential, a write to the branch pull requests land on (the ref list is read from the right, so a local ref holding spaces such as `HEAD@{0 seconds ago}:refs/heads/main` is still judged, and a line that cannot be read is a refusal, never a skip: the whole list is checked once, before every other check and whatever escape is set, and a ref source holding a newline is such a line; a read error on the list is refused too, whatever is set), a push that publishes an undeclared nested repository, and (to a GitHub remote) a push whose commits, diffs, tags, trees, paths or ref names (deleted ones too) carry the id of an advisory that is not published — an advisory counts as published when the pushed repository's own advisory is, when the global database (`GET /advisories/{id}`) answers 200 with a body that names that id and carries a `published_at` (a withdrawn advisory keeps it, so it passes; a 200 whose body names another id or none, or whose `published_at` is missing, null or not an RFC 3339 date, is unread and refused, with no listing consulted), or when — after a clean 404 from the global database — the organisation's published repository advisories (`GET /orgs/{org}/security-advisories`) list it, so an advisory published in a sibling repository of the same organisation passes. An advisory published in a repository of ANOTHER organisation passes when the pushed text cites it by URL (`https://github.com/<owner>/<repo>/security/advisories/GHSA-…`): after the same clean 404, the guard asks `GET /repos/{owner}/{repo}/security-advisories/{id}` for each cited repository (owner and repo checked against GitHub's name rules before any request, the request staying under the API base) and requires a `published_at` that is an RFC 3339 date (the same test as for every other answer); these requests spend the same 10-request bound and 30-second deadline as the listing below, a bare id with no URL is judged as before, and a refusal says apart whether that repository answered "not published" or the answer stayed unread (404, 401/403, rate limit, timeout, over the 8 MiB cap, bound or deadline reached, unreadable body), naming `owner/repo` and the condition. The org listing endpoint is cursor-paginated (it ignores `page`), so the guard follows the `Link: rel="next"` header, only to the API host (the token goes nowhere else), reading at most 10 requests of 100 entries and once per push for all the ids together; the 30-second deadline of the push's GitHub work, a next link that is not followed, the bound reached before the id is found, a truncated (over 8 MiB) body, and a 401, 403, 404, rate limit, timeout or unreadable answer all leave the id unread, which stays a refusal. Only organisation owners and security managers can read that listing: anyone else gets 403 or 404 and the push stays refused, as before; the refusal names the commit and line, never the id, and reads a git failure (an object git cannot push either excepted), an odd GitHub path or an unreadable ref list as a refusal; a push to a private repository is not judged; only the commits the remote does not report as already held are scanned (a push that creates a ref asks the pushed-to URL for its refs with `git ls-remote`; remote-tracking refs carry no provenance, so they are not trusted, and when the remote cannot be asked, or has more than 1000 refs, the whole history is scanned); `gist.github.com` and `ext::` spellings that name GitHub are refused; the way past is `GITSAFE_ALLOW_GHSA=1` in front of **one** command (exactly `1`) — whoever runs git, and whatever they run it with. For an **agent** (a push run with `CLAUDE_CODE_SESSION_ID` set, which the harness sets for every command it runs and which a user at a terminal does not have) it also refuses a push that would publish a commit whose own message carries a `Refusal-Removed` trailer that mutsweep (go-fleettools/mutate) would honour: the hook reads the real message of each commit reachable from the pushed tip (and not under the old tip of the ref when this repository has it: a force push over a tip it never fetched is judged on the rest), with the `git log` trailer format mutsweep uses and its rule (`<file>:<func>: <reason>`, a reason that is not empty), whatever wrote the message, and without the command-line git configuration (`-c`, `GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`) that mutsweep drops, with the encoding fixed; a remote-tracking ref is NOT evidence that a commit is published (a fetch from any clone, `git update-ref refs/remotes/x/y`, a renamed or re-added remote, a stale ref of a deleted branch all make one), so none is consulted. Only when the pushed range holds a commit with such a trailer does the guard ask the URL this push goes to what it holds (`git ls-remote`, bounded, no prompt) and leave out the commits reachable from the tips it advertises and this repository holds; the ordinary push has no such commit and makes no network call. A trailer already on the remote, a merge of main included, therefore does not count. There is no variable, flag or trailer that lifts it: the refusal names the commit and the trailer, and says to restore the refusal or add the new one beside it; a misreading of a kept refusal is a defect to report to go-fleettools/mutate. It says the commit can still be reworded only when the remote answered completely and EVERY tip it advertises is held here (so the commit is on none of them); when a tip is not held, or the remote could not be asked, it says the commit may already be published, to `git fetch` first, and gives no advice to rewrite it. The ref list is read from the right (a source such as `HEAD@{0 seconds ago}` holds spaces) and a line that cannot be read is refused, never skipped; a SHA-256 repository is judged like any other. A commit git cannot read in what the judge must walk is a refusal naming the ref; an object missing below the old tip is not walked, and a broken remote-tracking ref is not part of the pushed history. A shallow clone is said on stderr (the check may not see everything) and the push goes on. Limits: with the remote unreachable, a push whose history holds such a trailer is refused as "may already be published"; the whole pushed history is scanned (no `--remotes` cut), whose cost and that of the extra `ls-remote` are not measured; a fork push of a commit already on upstream with a trailer is refused; the session variable can be unset by a command guard-bash allows. guard-bash denies `git push --no-verify` (and `--no-veri`), a raw `git push` and `git -c core.hooksPath=/dev/null push`, and `gitpush` refuses `--no-verify` itself; a push from another machine and an edit in the GitHub web editor never reach this hook. |
| `gitpush` | Pushes without a token ever reaching a command line: it **names** a credential helper rather than reading the secret, refuses a remote URL that carries one, and redacts what it prints by shape. Takes the same arguments as the command it replaces. |
| `git-credential-tokenfile` | A minimal credential helper: serves a token file to git over a pipe. Answers only `get`, only for one host, and refuses to write when stdout is a terminal. Rename it for your own account — git finds helpers by the `git-credential-` prefix. |
| `ghmerge` | **Review gate (go-fleettools/fleettools#398):** refuses unless given `--review <URL>` (a review or comment on THIS pull request that holds the head commit's full 40-character SHA, read from the API, in the state APPROVED or COMMENTED, and a line that is exactly `Verdict: MERGE`, `Verdict: MERGE-OK`, `Verdict: SOUND` or `Verdict: APPROVE`; prose is never read for a verdict, so "The DEFECT of round 1 is fixed. Verdict: SOUND" passes; a verdict may be bound to a commit, `Verdict: MERGE-OK at <40-hex SHA>` (also `Verdict:MERGE-OK at <SHA>`, single spaces, the word upper case), and is then accepted only when that SHA is the full head SHA of the pull request: another SHA or an abbreviation refuses, naming both; several `Verdict:` lines in one comment must agree in word and, where bound, in SHA (a bare line beside a bound one of the same word agrees), or the comment refuses naming both lines; a bare `Verdict: WORD` behaves as before; every line of a comment is read in full, however long, and a comment larger than 1 MiB (GitHub allows 65536 characters) refuses rather than being read in part, and a quoted verdict line in a refusal is clipped to 120 bytes (go-gitsafe/gitsafe#206); a `Verdict:` line inside a fenced code block or a blockquote is ignored, `**Verdict:** SOUND` counts, and a `Verdict:` line whose value is DEFECT, BLOCK or any other non-approving word, or no such line, refuses), by someone other than the author or committer of ANY commit of the pull request (read from `pulls/N/commits`, all pages) or its opener; the opener is required and an empty one refuses, and a commit whose author or committer has no GitHub account cannot be shown to differ, so it needs the attestation below. Headings, list items, emphasis, HTML comments and indented code are read as CommonMark does (`## Verdict: DEFECT` refuses, `<!-- Verdict: SOUND -->` does not count). **Threat model:** the gate guards against unreviewed merges and releases by honest-but-forgetful sessions, not against a write-access holder forging identities (whoever can forge commit identities can already merge through the API without ghmerge). Independence is judged from GitHub logins: the opener, and the author and committer of each commit. Git identities are forgeable, and the API reports no pusher, so an author who pushed commits under another person's e-mail and then reviews cannot be told from a real reviewer; a null login counts as not independent and is stamped. When the reviewer cannot be shown to differ (all fleet sessions, AI reviewers included, post under the author's account) and the body carries a `Reviewed-by: <N> agent(s), <model(s)>` line (an ATTESTATION, not proof of identity), it is a WAIVER: stamped on the pull request as `WITHOUT independent review` before the merge, never passed silently. **Per-agent verdicts:** when that summary LINKS 2 to 10 verdict comments that each sit on THIS pull request (the API's `issue_url` must say so), are written by the summary's own account, are readable (an unreadable one is ignored and never upgrades), name the full current head SHA, carry an approving `Verdict:` line and a `Reviewer-agent: <id> (<model>)` line (id and model in `[A-Za-z0-9._:-]`, at most 64 characters, printed in code spans), with distinct ids, the output and the stamp read `reviewed by N independent adversarial AI agents (<model>): verdicts <urls>, each bound to <sha7>; all comments posted from the same GitHub account (<login>), so agent independence is attested by the per-agent comments, not proven by identity` instead of `NOT independent` / `WITHOUT independent review`. The first 10 linked comments are always read, and a DEFECT, BLOCK or any other non-approving verdict in any of them refuses the merge whatever the link order, the account or the SHA it names (with more than 10 links nothing is upgraded); except that a linked comment whose Verdict lines are only DEFECT or CHANGES is skipped, and named in the output, when it is bound to an older full SHA (no abbreviation of the head), sits on THIS pull request, is written by the citing review's account and carries the same `Reviewer-agent:` line as the citing review; a BLOCK, alone or beside them, is never skipped; likewise a linked comment with a `Verdict:` line that cannot be parsed (for example `**Verdict: APPROVE.** This commit answers...`) is skipped, and named, only when every such line BEGINS with an upper-case `APPROVE`, `MERGE`, `MERGE-OK` or `SOUND` followed by `.` or `!` (emphasis stripped) or the end of the line, AND the same comment also holds a clean, parseable `Verdict:` line with that same word, so that the line only restates a clean approval, and the text after the terminating `.` or `!` holds no hedge word (never, don't, without, unless, until, but, however, if, after, before, once, pending, except, wait, hold, retract(ed), conditional, premature, needs anywhere after it, and a negator (not, no, never, n't, cannot, can not) in a sentence that is only negators and "yet" (`Not yet.`, `No.`) or that holds an action word (merge, mergeable, ready, land, ship, approve, release, stems included); a sentence ends at `.`, `!` or `?` followed by white space or the end of the line, so `v1.2 not ready` is one sentence; whole words, case and look-alikes folded: `APPROVE. Never merge this as is.` and `APPROVE. Fine. Not ready to merge.` refuse). The authority is the superseding clean review by the same Reviewer-agent on the same head; this prose scan is best-effort defence in depth, not a parser of English (any other unparseable value refuses: `block`, `REJECT`, `CHANGES_REQUESTED`, `DO NOT MERGE`, and conditional approvals such as `MERGE after the L2 fix lands`, `APPROVE if CI passes` or `APPROVE, but ...`), its other `Verdict:` lines are approving and agree in word, no refusal word (block, defect, defects, changes, reject, rejected, "do not merge", whole words, case, look-alike letters and zero-width characters folded) appears anywhere in its body, it names the head or a 40-hex SHA that is a commit of this pull request (a random SHA or one of another branch does not bind it; an abbreviation neither binds nor refuses, so a comment that names the full head AND an abbreviation of it is bound; the DEFECT/CHANGES case is bound the same way, which is a DELIBERATE TIGHTENING of the earlier rule that accepted any 40-hex run: an older head dropped from the pull request by a force-push now refuses; unreadable commits refuse), sits on THIS pull request, is written by the citing review's account and carries the same explicit `Reviewer-agent:` line as the citing review; the citing review's own `Verdict:` lines must all parse, and each failed condition is named in the refusal; a different-login reviewer keeps its classification; any other doubt (one link, another pull request, a stale SHA, a missing line, a repeated id) keeps the waiver wording unchanged. One case refuses instead (go-blas/blas#36): a linked comment is named, with each line, when the lines meant as `Reviewer-agent:` lines are not exactly one well-formed one. A line is meant as one when the letters it starts with are the key, in any case and whatever follows (any separator or none, `Reviewer-agents`, `Reviewer-agent id:`), and whatever wraps or disguises it (heading, list, table or emphasis marks, HTML tags and entities, link syntax, a line wholly in backticks, full-width, mathematical, look-alike or zero-width characters, an indented line inside a list item). Quoted text is what it is for the `Verdict:` line: a `>`-quoted line is neither an attestation nor a malformed one, so quoting an earlier header above your own line is accepted. Code blocks and HTML comments are not read, and a code span followed by prose (`` `Reviewer-agent:` lines are strict ``) is a mention. The check runs before a comment is skipped as superseded, and on the citing summary when its line is what supersedes. This holds with no `Verdict:` line too, so a copied `Reviewer-agent: <id> (<model>)` template refuses. A summary with no such link is unaffected. **Refusing as a reviewer:** write `Verdict: DEFECT` or `Verdict: CHANGES` (`BLOCK` also refuses, and is never superseded). Any other word, such as `CHANGES-REQUESTED`, refuses too, but is not one of those two, so a later verdict does not supersede it. The `Reviewer-agent` lines are as forgeable as `Reviewed-by`: the stamp says so. `--no-review "<why>"` is the other way out (no control or zero-width characters; the reason is shown in a code span so mentions and references stay inert). Neither flag is a refusal; an unreadable review is UNREAD, exit 5. The merge request carries the reviewed head `sha`, and ghmerge refuses if the head moved after the review was judged. The review check runs before anything else, also for an already merged pull request. `ghrelease` takes the same two flags; for an already merged pull request it stamps the waiver as a pull request comment before it tags, so a failed release can be resumed with `-release-only`. Merges one pull request, and only on evidence: a check actually ran, every check that ran passed, and GitHub says it is mergeable. "Nothing failing" is not "everything passed" -- a pull request with no merge ref never runs a workflow, and the silence reads as green. It refuses a body that mentions an open issue without `Closes`/`Refs`, and closes what GitHub left open after the merge (`--issues-waiver` to override). It also refuses a closing keyword that its own sentence negates, or that one text says and another contradicts (body vs commit), with no waiver; an unreadable or incomplete commit list is UNREAD, exit 5; `--commit-message <text>` (squash) replaces the commits' messages in that judgement and in the squash commit; see "Closing keywords that say the opposite". It refuses a Go change in a tagged module (the root's `vX.Y.Z` tags, or a nested module's `<dir>/vX.Y.Z`, each judged on its own) that no tag will carry and names `ghrelease OWNER/REPO N [<dir>/]vX.Y.Z` (`--no-release '<why>'` to override). **Stacked pull requests:** before it deletes the merged head branch (also under `ghrelease`, which merges through it) it retargets every OPEN pull request of the same repository whose base is that branch onto the merged pull request's base, reading each one back to verify, because GitHub otherwise CLOSES them (go-avkit/avkit#102, go-avkit/decode#31). If any retarget fails the branch is kept, the pull request is named, and it exits 4 after saying the merge itself happened. With `--wait 30m` it also waits out a 403 that names the instant the window reopens, instead of handing that clock to a person. |
| `ghnew` | Creates a repository that **already has a default branch**, so no commit of yours ever has to land on it unreviewed. An empty repository has no branches, `gh pr create` has no base, and the way out that presents itself is pushing straight to the default branch — four repositories were bootstrapped that way here in one afternoon. It asks GitHub to write the first commit, then **looks** to confirm the branch is there before saying it worked. There is no flag to skip that. |
| `ghscopes` | Says which account a token belongs to and what it may do, exiting non-zero if a demanded scope is missing. Check a token's scopes with this, **never** by printing it. |
| `ghpkg` | Lists and deletes the versions of a published package. Refuses to delete without `--yes`, printing what it would remove; refuses a tag that names no version or two; and **names the other tags on the manifest it is about to delete**, because several can point at one. |
| `guard-bash` | Refuses a shell command that would put a secret on a command line, **before it runs**. An agent harness hook: it reads the command on stdin and answers with a deny. The rule it enforces was written down in three places and broken anyway — see below. |
| `guard-read` | A PreToolUse hook for the **Read** and **Bash** tools: refuses a call that would DISPLAY a file holding a credential, judged by opening the file and scanning its content (JWT, PEM private keys, GitHub/GitLab/AWS/Slack tokens, `password`/`secret`/`token` keys in TOML, YAML, JSON, INI). Never echoes the value; names the file, the kind and `secretpeek`. See below. |
| `secretpeek` | Shows a config or credential file by PROPERTIES: mode, size, format, and its keys with each value replaced by a class (`<secret jwt, 412 bytes>`, `<url https://host:port>`). `--key K` prints one value only for a known non-secret key whose value has no secret shape. |
| `credscan` | Finds credentials embedded in git remote URLs across a whole machine, and strips them. Tells a secret from a username by SHAPE, so `ssh://git@github.com/…` is not a finding — and reports a credential's properties, never its value. Exits non-zero when it finds one, and exits 3 rather than 0 when it could not read what it walked. |
| `git-post-checkout-guard` | The **global** post-checkout hook. A clone is where a credentialed URL gets WRITTEN, and git has no hook before one, so this is the earliest a hook can run: it takes the credential out of .git/config before the next fetch echoes it, and says so while you are still looking. It cannot stop the clone — see what it does not cover, below. |
| `glscopes` | `ghscopes` for **GitLab**: which account a token belongs to, its scopes and when it expires — asked of the instance with the token in a header, never read out of the file. Exits non-zero if a demanded scope is missing, and knows GitLab's containments (`api` ⊃ `read_api`, `write_repository` ⊃ `read_repository`, but **not** `write_registry` ⊃ `read_registry`). |
| `glci` | How the latest **GitLab** pipeline of a branch, tag or merge request (`'!1'`) went, job by job, with the end of each failed job's log, cleaned and **masked**. `-watch` waits for the end. Exits 4 when there is **no pipeline at all**: nothing ran, so nothing passed. |

### Every one of them answers `-h` with 0

Measured 2026-10-18 by building each command and asking it: **10 of 12 answered
`-h` with a non-zero status.** Now 0 of 12. `ghrelease -h`, typed to read its
flags, printed its usage and exited 2 — which is what started this.

The flag package reports a help request as an error like any other,
`flag.ErrHelp`, and the shape every command here was written with cannot tell
it from a typo:

```go
if err := fs.Parse(args); err != nil {
	return 2
}
```

`flag.ExitOnError` *does* tell them apart — `os.Exit(0)` for `ErrHelp` — but
every command here uses `flag.ContinueOnError` so that `run()` can be tested
instead of exiting the process, and that choice silently gave the distinction
up. `cliflags` decides it in one place now, and that is also the only place the
help branch has to be covered: ten hand-written copies would be ten branches,
and **none** of the ten had covered it.

These are the tools somebody reaches for while holding a credential they must
not print, so the moment to find out what `ghpkg delete` takes is before
running it — and a tool that answers the asking with an error is one people
stop asking.

⛔ **Two measures, two different blind spots, and each caught what the other
missed.** Reading sources said `credscan` was broken and said nothing about
`ghscopes`; running the binaries said the opposite. Both were right:
`credscan -h` was already 0 while `credscan scan -h` was **2**, which only the
source could show; and `ghscopes` has no flag set at all, so its parse loop
appended `-h` to the list of **demanded scopes** — it read the token, asked
GitHub, and reported that a scope called `-h` was missing. Three commands
dispatch on a subcommand, where `-h` is not a verb: `ghpkg -h` reached "no such
command" and exited 2 with the flag set never seeing it.

⛔ **And no two of the commands that asked this by hand knew the same spellings
of it.** `credscan` knew three of the four and missed `-help`, so `credscan
-help` printed the same usage text as `credscan -h` and exited **2** instead of
0; `gitpush` knew two, `-h` and `--help`; `ghpkg` and `ghscopes` knew none.
`helparg.Is` is the one list.

### Moving to cobra without breaking every invocation ever written down

The fleet's command-line tools use [cobra](https://github.com/spf13/cobra), and
these did not. Migrating is mostly a pleasure — cobra answers `-h`, `--help`
and the `help` verb with 0 **by construction**, because `command.go:1148` turns
`flag.ErrHelp` into print-help-and-return-nil, so the defect above becomes
unrepresentable rather than fixed — but it arrives with two silent breaks.

⛔ **A single dash is not a long flag to pflag, it is a cluster of shorthands.**
`pflag@v1.0.9 flag.go:1038` takes `-host` apart as `h`, `o`, `s`, `t`. Every
invocation written down in this README, in CI and in the notes on this machine
uses that spelling — `ghnew -public`, `hookcheck -settings`, `ghrelease -since`,
`glscopes -host` — and **`go test` stays green through all of it**, because
tests drive `RootCmd` with arguments they spell themselves.

⛔⛔ **And it does not always fail. Sometimes it obeys, wrongly.** When a long
flag's first letter happens to be a declared shorthand *of the same command*,
pflag does not refuse the cluster — it reads the shorthand and takes **the rest
of the cluster as its value**. Measured 2026-10-31, and it is this repository's
own code: `--file` carries `-f`, so

```
glscopes -file /tmp/tok     →    file = "ile",  operand "/tmp/tok"
```

and `/tmp/tok` is then checked as a **demanded scope**, with a token in hand.
No error anywhere. That is why the control in
`TestEveryLongFlagStillTakesOneDash` is written as *did not arrive intact*
rather than *failed*: written as *failed*, it passed. `-f` (`--file`) is the
only shorthand declared so far, in `glscopes`, `ghscopes` and `glci`, which
means every shorthand a later migration adds brings this trap with it for the
flag it abbreviates — `TestTheSingleDashFileSpellingIsNotTheShorthand` asserts
both directions, in each of those three.

⛔ **`-help` is the sharpest case, because it undoes the section above.**
`command.go:919` hands a parse error to `FlagErrorFunc` *before* it looks at
the help flag at `:926`, so `-help` — read as `-h` plus an undeclared `e` —
exits non-zero even though the help flag was set on the way past. And `help`
is never declared at all for a command with no subcommands
(`command.go:1264`), so it arrives as an operand: the ghscopes defect, reborn.

`cliflags.LegacyArgs` adds the second dash, and it **enumerates rather than
lists** — `VisitAll` over the very flag set that is about to parse, after
`InitDefaultHelpFlag` so that `help` is in it. The fleet's other answer to this
is a hand-written map of seventeen names (`gopin`, go-fleettools #142); the
eighteenth flag somebody adds is the defect, and enumeration cannot have one.
`cliflags.Run` holds the exit-code contract in one place: **0** for work or for
a question in any of the four spellings, **2** for a misuse, **1** for a
failure — a distinction cobra does not make, since `Execute` returns one error
for both, so the two places a misuse can arrive are wrapped and everything else
is a failure by elimination.

| | |
|---|---|
| migrated | `credscan`, `ghpkg` and `ghrelease` (their verbs — `scan`/`clean`, `list`/`delete`, `backfill` — are real subcommands) `ghmerge` `ghnew` `ghrunner` `ghscopes` `glci` `glscopes` `hookcheck` `reauthor` |
| still on `flag` | none: `cliflags.ParseFlags` and `cliflags.IsHelpError`, the helpers for the `flag` package, were removed with the last of them |
| **deliberately not cobra** | `gitpush` `guard-bash` `git-credential-tokenfile` `git-pre-push-guard` `git-post-checkout-guard` |

<!-- docsym:allow cliflags.ParseFlags cliflags.IsHelpError -- the row names them to say they were REMOVED, so the code is right not to have them -->

That last row is not laziness. `gitpush` forwards its whole argument list to
`git push`, so `--force-with-lease` and `-u` are **operands it must not
interpret**; the hooks are handed their arguments by git; `guard-bash` and the
credential helper read a protocol on stdin. A parser is the wrong shape for all
five, and `helparg.Is` — six lines, no imports — is how `gitpush` answers a
question instead.

#### What the dependency cost, measured

⛔ **That check used to live in `cliflags`, beside the cobra adapter, and
`gitpush` imported it for those six lines alone** — linking cobra and pflag,
which it never calls, into the one command that exists so a token never reaches
a command line:

```
gitpush  v0.21.1, before cobra    3 462 018 bytes
         v0.27.0                  3 835 570      +373 552   +10.8%
         with helparg             3 425 154      −410 416   −10.7%
```

Smaller than before the migration, because `helparg` imports nothing at all —
not even `flag`, which the old `cliflags` needed. `spf13` now appears **zero**
times in `gitpush`'s build info. `gitpush`'s own source already argued this
case: `errorsAs` is written out there by hand rather than imported, *"kept
local so the import list of a security tool stays as short as it can be"*.

⭐ **And the hottest path was measured at the same time, because it is the one
that matters most**: `guard-bash` runs on *every* Bash call on a machine that
has it wired in. 4 547 538 → 4 547 682 bytes, 144 bytes of noise. It imports
none of this.

⛔ **A note that was wrong, now corrected:** the comment left behind by the
migration said the four-spelling check "stays for the five commands that are
deliberately not cobra". Only **one** of those five ever called it. The hooks,
the credential helper and `guard-bash` are invoked by git or by the harness and
answer no question at all — measured by reading every import of the package.

**`ghbudget`** is the one place the fleet reads GitHub's REST budget (how much is
left, until when, who spent it), where five private copies used to be.
`ReadRateLimit` asks `GET /rate_limit` (free, [documented as not counted against
the primary limit](https://docs.github.com/en/rest/rate-limit/rate-limit)) and
returns one `Reading` per resource; `FromHeaders` reads the same numbers off the
[`x-ratelimit-*` headers](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api)
of a response already received. `Recorder` wraps an `http.RoundTripper` and appends one
JSON line per response to `~/.local/state/ghbudget/calls.jsonl` (mode 0600,
rotated at 1 MiB to `.1`, one `O_APPEND` write per line): session
(`CLAUDE_CODE_SESSION_ID`), program, method, a templated route (never the query),
status, the reading, whether a 403/429 was a secondary limit, and a token
**fingerprint** (8 hex of its SHA-256, never the token). A write failure never
changes the caller's result. `ReadLedger` is bounded and counts torn lines;
`Attribute` turns a ledger into per-session spend plus an `Unattributed` line that is
never folded into zero. `ghrelease` is the first caller (its pre-merge preflight
and its HTTP client).

**`clonestate`** judges, with no network and no token, whether each clone and
linked worktree under a root is `current`, `behind`, `dirty`, `stale`, an
`orphan-worktree` or `unknown`. A measurement that failed is `unknown`, never
zero: a `git rev-list` error used to read as "0 behind", and the fetch age was
read from `.git/FETCH_HEAD`, which a linked worktree does not have (it lives in
the common git dir, [gitrepository-layout(5)](https://git-scm.com/docs/gitrepository-layout)).
git runs with no inherited `GIT_*`, `core.fsmonitor` and hooks off, and the
attribute source pinned to the empty tree, so a repository's own config cannot
run a command; no symlink is followed out of the root (counted in `Unread`);
credentials in a remote URL are stripped and counted. Verdicts are cached on the
mtimes of HEAD, the index, the HEAD reflog, FETCH_HEAD and packed-refs, for at
most two minutes. The "merged upstream" question is a `Merged` interface the
caller supplies, so the package itself makes no GitHub call.

`credurl`, `credfix`, `redact`, `protect`, `ghauth`, `glauth` and `cliflags` are the libraries under
them: one answers "is the part before the `@` a secret or a username" and holds
the one table of issuer prefixes every guard here asks, one walks a machine and
repairs what it finds, one hides
secrets by their shape wherever they appear (`redact.Redactor.Find` also says where
each one lies and what kind it is — a literal, an issuer's token, a URL's
userinfo — without returning the value, for callers that mask a stream or must
report what they masked; the go-llmflow gateway's `hide_secrets` guardrail is
one — since v0.17.1 it finds the issuers' prefixes and `://` with
`strings.Index` and runs its patterns only on the word around them instead
of stepping a regexp automaton through the whole text: identical results,
compared on 20,000 generated texts and by a fuzz target, and about 30 times
faster on the gateway's 2 KB benchmark prompt, 4 µs instead of 130 µs on an
Apple M4 Max on 2026-10-26, measured on a loaded machine and so only an order
of magnitude), one answers "does this push write
the branch pull requests land on", and one reads a credential without ever
putting it where a second process could see it — and knows that GitHub's scopes
are a hierarchy, so a token ticked `write:packages` is not told it cannot read
them.

## A repository with no branch is how a commit reaches main unreviewed

`gh repo create` makes an empty repository: no commits, no branches, no default
branch. So `gh pr create` has nothing to open a pull request *against*, and the
first commit cannot go through one. What presents itself instead is a direct push
to `main` — and that is how four repositories got their first commit here in one
afternoon, none of them reviewed and none of them tested, because there was
nothing there yet to test.

The pre-push hook did not stop it either, and should not have: it refuses a write
to the branch pull requests land on, and a branch that does not exist yet is not
that.

⛔ **And how the hook knows which branch that is can be stale.** It reads
`refs/remotes/<remote>/HEAD`, which git writes **once at clone time** and never
refreshes on its own. A clone made from **another clone** — the isolation pattern
recommended here for parallel sessions — inherits the *source* clone's HEAD, so it
can name the other session's working branch, and setting `origin`'s URL to the real
remote afterwards does not update it. Measured 2026-10-31: `gitpush
--force-with-lease origin flag-to-cobra` was refused as "that is where pull requests
land" while GitHub said the default branch was `main`.

The guard was **right to fire** and is not loosened: `main` and `master` are
protected by **name** as well, so with `origin/HEAD` pointing elsewhere a push to
`main` is still refused — verified in both directions with a local fixture. What was
missing was the reason, so the refusal now says when the name came from that cache
and names the one-command repair:

    git remote set-head origin --auto

There is a second trap in the same place. Push a **feature** branch first to an
empty repository and GitHub adopts *that* branch as the default. The repository
then has no `main` at all, and its default branch is named after whatever happened
to go up first. One of those four needed its default branch reset by hand
afterwards.

`ghnew` removes both by having GitHub write the first commit:

    ghnew -public go-compressions/adc "Apple Data Compression, pure Go"
    ghnew -private me/notes
    ghnew -public -clone go-filesystems/xar "the macOS .pkg container"

The repository arrives with `main`, a LICENSE and a README, all of them GitHub's
work rather than yours — so from your first line of code onward, everything is a
pull request.

`ghnew` refuses a repository that exists, but not a name that is only a rename
redirect: after `PATCH repos/<o>/<old> name=<new>` GitHub keeps answering
`GET repos/<o>/<old>` with the renamed repository, and creating a repository under
the old name is allowed (it drops the redirect). The name counts as taken only if
the answer's `full_name` equals the one asked for, ignoring case; otherwise
`ghnew` says on stderr that the name was a redirect to `<o>/<new>` and creates it.

Three things it refuses, and each is the interesting part:

- **It will not tell you it worked without looking.** `auto_init` is a request,
  not a guarantee: an invalid licence keyword gives a 201 for the repository and
  no initial commit. So it reads the ref back, retrying while GitHub finishes
  writing it, and if the branch never appears it says so and tells you **not** to
  push — which is the one moment that advice matters.
- **It insists on `-public` or `-private`.** Neither default is safe: one
  publishes something nobody asked to publish, the other quietly makes a
  repository the fleet's tooling cannot see.
- **It will not adopt a repository that already exists**, because "already there"
  says nothing about whether it has a default branch.

There is deliberately **no flag for creating one without an initial commit**. That
is the whole defect, and an option to switch it off would be an option to have it
back; a test asserts the flag does not exist. `gh repo create` is still there for
anyone who genuinely wants an empty repository.

## Installing

**Where they land.** `go install` writes to `GOBIN`, and `GOBIN` defaults to
`$(go env GOPATH)/bin` — which is **not necessarily a directory your `PATH`
contains**. On the machine these guards were written for it is not: six commands
built on 2026-10-08 sat unused in `~/go/bin` while the copies actually being run
were older ones in `~/.local/bin`. An install that lands outside `PATH` looks
exactly like an install that worked.

So say where, and check afterwards that the shell agrees:

```
export GOBIN=~/.local/bin          # or wherever your PATH looks

go install github.com/go-gitsafe/gitsafe/cmd/gitpush@latest
go install github.com/go-gitsafe/gitsafe/cmd/git-credential-tokenfile@latest
go install github.com/go-gitsafe/gitsafe/cmd/git-pre-push-guard@latest
go install github.com/go-gitsafe/gitsafe/cmd/git-post-checkout-guard@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghmerge@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghrelease@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghnew@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghscopes@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghpkg@latest
go install github.com/go-gitsafe/gitsafe/cmd/ghrunner@latest
go install github.com/go-gitsafe/gitsafe/cmd/credscan@latest
go install github.com/go-gitsafe/gitsafe/cmd/reauthor@latest
go install github.com/go-gitsafe/gitsafe/cmd/guard-bash@latest
go install github.com/go-gitsafe/gitsafe/cmd/guard-read@latest
go install github.com/go-gitsafe/gitsafe/cmd/secretpeek@latest
go install github.com/go-gitsafe/gitsafe/cmd/hookcheck@latest
go install github.com/go-gitsafe/gitsafe/cmd/glscopes@latest
go install github.com/go-gitsafe/gitsafe/cmd/glci@latest
go install github.com/go-gitsafe/gitsafe/cmd/guardscan@latest
go install github.com/go-gitsafe/gitsafe/cmd/prbody@latest

which -a gitpush ghrelease git-credential-tokenfile   # one path each, the one you meant
```

`ghrunner remove --org O --id N [--name X]` deletes an offline, idle organization
runner registration through the API alone (no `--host`): it reads the runner first,
refuses (sends no DELETE) unless it is `offline`, not busy and matches `--name`, and
requires a 404 on the read-back. `gh api -X DELETE orgs/O/actions/runners/N` is
refused by guard-bash and names this verb. Known edge: a runner literally named
`remove` given with the single-dash `-name remove` selects the subcommand.

⛔ **`git-credential-tokenfile` is not optional.** `gitpush` names `tokenfile` as
its credential helper, and git resolves that to `git-credential-tokenfile` on
`PATH`. Without it there is nothing to serve the token and the first push fails —
which is the moment someone reaches for a URL with a credential in it. This list
left it out, along with `ghrelease`, which has a section of its own above;
`TestTheInstallListNamesEveryCommand` now keeps the list and `cmd/` in step.

The hook goes where git looks for hooks in every repository:

```
git config --global core.hooksPath ~/.config/git/hooks
cp "$(go env GOPATH)/bin/git-pre-push-guard" ~/.config/git/hooks/pre-push
cp "$(go env GOPATH)/bin/git-post-checkout-guard" ~/.config/git/hooks/post-checkout
```

### Are the installed hooks still the current guards?

Those two files are COPIES, and a copy that has fallen behind still works — it
only judges with older rules, and nothing noticed. `hookcheck -git` judges them
the way `hookcheck` judges the Bash guards, by what they ANSWER and not by a
version string:

```
hookcheck -git             # run the ACTIVE pre-push and post-checkout, report
hookcheck -git -install    # recopy the ones that answer wrongly, then report
```

It runs the file git itself would run — the one NAMED `pre-push` /
`post-checkout` in the global `core.hooksPath` (or `-hooks-dir`), never a
homonym elsewhere — in throwaway repositories under the user cache directory:
a credential in the remote URL, a write to `main`, a commit holding a 1 MiB
blob (the rule added in v0.40.0), and, as the half that keeps a guard from being
worked around, an ordinary push and a clean checkout that must go through. The
version the file was built from is printed as context, never as the verdict.

`-install` copies from `PATH` (or `-from <dir>`), keeps the old file as
`<name>.bak-<stamp>`, leaves a hook that answers right AND is the source's build
untouched, and fails if the copy still answers wrong — a stale source is not a
cure.

Said plainly: a probe tells two builds apart only where their rules differ. The
two guards and every package they import are byte-identical from v0.40.0 to
v0.60.0 (the stale-base, empty-push and amend rules live in `gitpush`, `ghmerge`
and `guard-bash`, not in a git hook), so a v0.45.0 copy answers exactly as the
current one, which is how the fleet found its active hooks at v0.45.0 beside
v0.59.0 binaries. No row can show that, and a green line for it would be true
and useless, so the exit status says it:

| exit | meaning |
| ---- | ------- |
| 0 | every row right, and the hook is the source's build |
| 1 | a row answered wrong, a hook is missing, or nothing could be judged |
| 3 | every row right, but the build differs from the source's (or either has no readable version): UNDETERMINED, not a pass; `-install` recopies it |

"How many releases behind is it?" is deliberately not answered here:
`staletools -releases` answers it, and already marks the hook git runs
(`<core.hooksPath>/<hook-name>`). `hookcheck -git` judges behaviour only, and
does not duplicate it.

A copy older than v0.40.0 reads red (exit 1). The versions are printed beside the
exit-3 statement as context, never as a verdict on behaviour. A new rule in a
guard needs a row in `hookcheck`'s `gitCases` the day it ships.

## What the hook refuses, and what it deliberately allows

**A URL that carries a credential.** The offending string is never printed —
repeating a secret in order to complain about it is the mistake itself.

**A write to the default branch.** Work goes onto a branch and lands through a
pull request, so the checks run against it and somebody can read it first. The
refusal prints the recipe rather than only saying no.

A guard that gets in the way is a guard that gets switched off, so three things
go through untouched:

- **Tags.** A release tag is pushed to a repository whose default branch is
  protected all day long.
- **Creating** that branch. A repository whose `main` does not exist yet has
  nothing to open a pull request against.
- `GITSAFE_ALLOW_DEFAULT_BRANCH=1` in front of **one** command — an act, not an
  oversight, and it says in the transcript what was done.

`main`, `master`, and whatever the remote's own HEAD points at are protected.
The remote not answering is not fatal: the two usual names are defended anyway,
so this still works on a train.

**A nested git repository nobody declared.** A directory that is itself a
repository is recorded as a GITLINK — a tree entry holding a commit id and
nothing else — and `git add -A` records one for every such directory it finds,
silently and all at once. Nineteen per-session agent worktrees under `.claude/`
went up to a public repository in a single commit that way, and had to be
rewritten and force-pushed back out.

The rule is structural rather than a list of directory names, because a list
would have to guess at `.claude`, `.idea`, `node_modules`, a checkout somebody
made in place — and would be blind to the twentieth. What is actually wrong is
narrower: **a gitlink that no `.gitmodules` declares is not a submodule, it is an
accident.** A real submodule is always declared, since that is the only way a
clone can restore it.

Three things go through untouched:

- **A declared submodule.** It is in `.gitmodules`, so it is deliberate.
- **A gitlink the remote already has.** A repository that has always carried one
  is not made worse by the next push; only the push that INTRODUCES one is
  refused. A guard that refused every push in such a repository would be
  switched off within the hour.
- `GITSAFE_ALLOW_GITLINK=1` in front of **one** command.

The refusal names each path and prints the recovery: `git rm -r --cached`, an
amend, and the `.gitignore` line that stops it coming back.

**A large file, in any commit the push sends.** go-quake1/engine#79 picked up
a 14 MB build binary through `git add -A`, and the next commit removed it. Main
received a squash and stayed clean, but the binary is still served from the
pull request's head: GitHub keeps `refs/pull/*`, and the owner cannot delete
those refs. A check on the final tree, like CI's "nothing big is tracked",
cannot see such a file.

The objects a push sends can. The guard runs `git rev-list --objects
<new> --not <old> --remotes=<remote>`, then `git cat-file --batch-check`, and
refuses every blob of **1 MiB** or more. The refusal prints the path, the size
and the blob id.

- **A repository pushed for the first time** has no base, so every large file
  in it is reported.
- **When git cannot read the push** (an unknown sha, a deletion), the guard
  says nothing, and the other judges still apply.
- **A large file that really belongs in the history**, such as a corpus or a
  font: put `GITSAFE_ALLOW_BIGBLOB=1` in front of **one** command.

## Chaining

Setting `core.hooksPath` makes git look **only** there, which would silently
disable any hook a repository installs for itself. The guard runs the
repository's own `pre-push` afterwards, and replays the ref list it read on
stdin — a hook that swallowed its own input would leave the local one deciding
on silence.

## Why a credential helper rather than a URL

`git -c credential.helper=X` **appends** to the helper list, and git asks them
in order — so an already-configured helper answers first and yours is never
consulted. That is not theory: it is what sent somebody to a URL in the first
place. `gitpush` clears the list at both scopes before naming its own.

Pure Go, no cgo, no dependencies outside the standard library. BSD-3-Clause.


## `reauthor` — a personal address in a root commit, reachable from every tag

    reauthor -identities <file> [-to "Name <email>"] [-dry-run] [<repo>]

A sweep of 660 repositories on one machine in August 2026 found four identifiers
where only the public one should have been, in **31** repositories. Two causes: the
root commit of most of them carried a personal address under the right name — and a
root commit is reachable from every branch and every tag — plus a run of commits made
with `git -c user.name` in one session.

It rewrites the commits that are **yours** and leaves everybody else's byte for byte.
Trees, messages, parents (merges included), author dates and committer dates all
survive: it reads and writes raw commit objects rather than passing dates through a
format, so an offset cannot be normalised on the way through. The working tree comes
out identical and every Go module hash stays valid, because a module zip is built
from the tree and not from the commit.

### Your identities are an argument, never a list in here

The shell script this replaces carried seven personal addresses and a personal name
in its source. Publishing that would publish exactly what the tool removes — and a
list in a program is wrong for a second reason: it names values instead of describing
them, so it dies the day one changes. There is no default:

    # one per line, blank lines and # comments ignored
    email: someone@example.invalid
    name:  Some Name

A **name** matches whatever the address is: a commit under your name with a
stranger's address is still yours. An **address** matches whatever the name is, which
is the case the first sweep missed — a name being right is not evidence the address
is.

⛔ Only your own identities belong in that file. The shell version's final check
grepped for an institution's domain, and that would flag a contributor whose address
is at the same institution and whose single commit is precisely what this tool exists
to preserve. This one checks the identities you named, and nothing else.

### What it refuses

- uncommitted changes to **tracked** files; untracked ones are nobody's business and
  a build directory is no reason to stop;
- a second run on the same repository, with a lock directory in the git dir. Killing
  the shell that started a rewrite does not kill the rewrite: in August 2026 that left
  two of them on one repository, both heading for `update-ref` and a hard reset on the
  same refs. `mkdir` is the test and the claim in one step;
- finishing quietly if **any ref's tree** changed — not just HEAD's, because a branch
  moved onto the wrong commit leaves HEAD's tree intact and is still wrong;
- finishing quietly if any of your identities is still reachable from a branch or tag.

### The defect the port fixes, measured

The shell version moved annotated tags with `git tag -a <tag> -m "$subject"`, and
`%(contents:subject)` is the FIRST LINE. On the same fixture, a tag whose message had
a body:

    before          after the shell script      after this
    v0.1.0          v0.1.0                      v0.1.0
                                                (blank)
    A body that                                 A body that must survive.
    must survive.                               Two lines of it.
    Two lines of it.

Three lines gone, and it printed `1 commits rebuilt, tree unchanged, nothing left to
publish` — a success. This rewrites the tag **object**, so the message and the
tagger's date survive and only an owned tagger identity changes.

### `-scan` — which checkouts still carry you

    reauthor -identities <file> -scan <root>...

The rewrite fixes one repository. Nothing says which ones need it, and the only
reason the 31 were ever found is that somebody looked. So the detection half runs on
a schedule, the way `credscan scan` does:

    # once a day, and it says something only when it finds something
    reauthor -identities ~/.git-identities -scan ~/src >/tmp/ident.log 2>&1 \
      || mail -s "reauthor" you < /tmp/ident.log

It is read-only and exits non-zero when it finds any, so cron or a launchd job can
gate on it. It counts the **committer** as well as the author: a commit somebody else
wrote and you rebased carries your address as committer, and that is published just
as visibly.

⛔ **Completeness is reported separately from the answer.** A checkout that would not
answer and a directory that refused listing are counted and said out loud, because a
scan that could not read must not be reported as a clean machine. An empty repository
is neither: `git log` exits non-zero there and that is not a failure to read.

⛔ **And it says WHERE, because the total on its own is the wrong number to act on.**
The first real sweep read as *"350 repositories carry an identity, in 50724
commits"*. That same scan, counting the thing you would actually fix:

    walked 485470 directories, 2084 checkouts
    59 of the carriers were worktrees of a repository already counted
    291 checkout(s) carry an identity of yours, in 38310 commit(s)
    172 distinct upstream(s) to fix; 117 of the carriers are further clones of one already counted

    by UPSTREAM, grouped by host:
       20355 commit(s) in  111 repo(s)   plmlab.math.cnrs.fr
       16992 commit(s) in   36 repo(s)   git.math.cnrs.fr
         697 commit(s) in   24 repo(s)   github.com
         212 commit(s) in    1 repo(s)   ssh.github.com
          54 commit(s) in    2 repo(s)   (no remote — published nowhere)

147 of the 172 are on an institution's own forges, where that institution's address
belongs and is not a leak. The number to act on is **25** — the two GitHub rows added
— and 909 commits.

⛔ **That number moved four times, and every time for one reason: the unit being
counted was not the unit that matters.**

| counted | github.com said |
|---|---|
| the total, all forges together | 350 repos / 50724 commits |
| the **path** | 12 / 280 |
| the **remote's host** | 88 / 13111 |
| the **repository** (worktrees folded) | 29 / 697 |
| the **upstream** (clones folded) | **24 / 697** |

The first of those was done by hand, in a throwaway script, and was wrong by a factor
of forty: a path does not say where a repository is published — almost all of the "71
with no remote" have one (only **2** have none), and dozens elsewhere in the tree point
at GitHub. **Post-processing that makes a tool's answer actionable belongs inside the
tool, where it is tested.** Beside it, nothing checks it.

The two keys are exact rather than heuristic. `git rev-parse --git-common-dir` is
*identical* for a worktree and its repository — 59 agent worktrees of one fork were
carrying 12414 duplicate commits on GitHub alone. And a normalised
`remote.origin.url` folds clones: `git@h:o/r.git` and `https://h/o/r` are one
repository, fixed once upstream.

⚠ But the **listing stays per checkout**. A clone can hold a commit that was never
pushed, and folding the list would hide it. The counts fold; the list does not.

One nuance this surfaces and does not resolve: `github.com` and `ssh.github.com` are
the same forge under two hostnames (the latter is GitHub's SSH endpoint on port 443).
Normalising would mean a table of host aliases in the source — a list that names
values rather than describing them, which is what `-identities` exists to avoid — so
both rows stay and the reader adds them.

It groups by the **remote's host and not the path**, and names the host on each
repository's own line as well: a summary that counts 88 repositories without naming
them is not actionable, and the reader then groups the output by path to find them —
which is the mistake above. A remote that is a local path is named as such rather than counted as "no
remote". The URL is read with this repository's own `credurl`, which already knows the
scp form `git@host:path` — two parsers of the same thing is how one of them ends up
wrong.

⛔ It needs the roots spelled out. It will not walk `$HOME` by default.

### It does not push

Every hash changes, so publishing means force-pushing branches **and** tags:

    gitpush --force origin --all
    gitpush --force origin --tags

`--force`, not `--force-with-lease`: the lease on a rewritten tag is stale by
construction and the push is rejected.

⛔ **And do not fetch in between.** `git fetch --tags` brings the old tags back down
and silently undoes part of the rewrite — it cost two repositories their tags in
August 2026, from a command run only to see what the remote held. Ask the remote with
`git ls-remote`, which writes nothing.

## `credscan` — a token in 117 remote URLs for three months

    credscan scan  [root...]              report; default root is $HOME
    credscan clean <root...> [--write]    strip them; a dry run without --write

A GitHub classic personal access token sat in the `origin` **fetch and push** URL
of 117 local checkouts for three months. Git prints a remote URL on any fetch, so
it was disclosed from the first day. Nothing on the machine noticed, because
nothing was looking.

Two detectors were written by hand during that incident and **both were wrong, in
opposite directions.** They are the specification:

| what it matched | what it got wrong |
|---|---|
| `://user:TOKEN@host` | **missed 5 checkouts** whose URL was `://TOKEN@host`. A credential does not need a username in front of it. |
| any `://…@…` | **flagged 55 URLs that were never leaks**: `ssh://git@github.com/o/r`, `git@plmlab.math.cnrs.fr:team/repo`. `git` there is an SSH login. |

So telling a secret from a username IS the job, and getting it wrong in the
second direction is the more expensive one: a guard that calls everyday remotes
leaks gets switched off, and then nothing guards anything. The verdict is made on
the SHAPE of the userinfo, never on the presence of an `@`:

| | |
|---|---|
| known issuers | `ghp_ gho_ ghu_ ghs_ ghr_ github_pat_` (GitHub), `glpat- gldt- glrt-` (GitLab), `xox[bpars]-` (Slack), `AKIA ASIA` (AWS) |
| a password half | present and not a documented placeholder ⇒ a credential, whatever it looks like. There is no legitimate reason for that half to exist in a remote URL. |
| anything else, long | ≥ 24 characters, digits and both cases, a token charset, per-character entropy above a word's — or ≥ 32 hex digits, since a digest has only one case |
| known benign | the bare login `git`; and `oauth2`, `x-access-token`, `token`, `gitlab-ci-token`, **as a username** — those names say the password is the credential, so with a password half the same URL IS a leak and the password is what is reported |
| `git@host:path` | its userinfo is a login by construction — ssh is handed it as one — so the entropy fallback does not apply there. A known issuer prefix still does: nothing beginning `ghp_` is somebody's login. |

The six cases of the table above are a test, each asserted in **both**
directions. A table of leaks alone would have passed for the too-broad detector.

### It never prints what it found

A finding names the repository, the host, the configuration key, and the
credential's **properties**: issuer prefix, length, and the first 12 hex digits
of its SHA-256, so two findings can be told apart and the same credential can be
recognised in two places.

    remote.origin.pushurl: GitHub classic personal access token (ghp_…), 40 chars,
                           sha256:d5f9c7412cb8, in the username of a URL for github.com

Not the value. A tool that printed the secret it found would be the leak it is
reporting. The prefix comes from the table rather than from the input, so even
the printed prefix cannot echo something unknown — and a username is only ever
repeated when it is one of the benign names above, because echoing a userinfo
this decided was harmless would disclose it in exactly the case where the
decision was wrong.

### It says what it walked

    walked 1379709 directories in 6m57s
    skipped 152 .git entr(ies) holding no configuration at all — … so no credential.
    found 2555 checkouts, 2293 distinct configurations, 0 unreadable
    skipped 243 director(ies) that refused listing: 136 the system refuses on policy
      (on macOS, a privacy container — a Messages store, a Safari profile, a Photos
      library, the Trash — which no chmod will open), 1 for ordinary permissions a
      person could grant, 106 that did not answer in time.
      ⚠ 106 did not answer in time — a network or device mount, not a refusal.
        Those are unread, and a later run may read them.
      ⚠ 2 of them are Trashes, where a deleted checkout keeps its configuration and
        its remote URL: the verdict below does not speak for them.
          /Users/…/.Trash
          /Users/…/Library/CloudStorage/MacDroid-…/.Trash
      --verbose names them.
    0 of them carry a credential: 0 URL(s) still do

Every run prints those counts, whether it found anything or not, and a
repository and its linked worktrees count once. A scan that could not read must
not report zero: a sweep here once printed "4 files" for 4413 because the
command it used had no such flag, and it read as a success.

**The refusals used to be a bare number inside the line above**, two lines from
the verdict — `0 unreadable, 243 directories refused listing` — while the `.git`
line right above it explained its own number in full. A reader could not tell a
coverage gap from a non-gap, in the output of a tool whose whole purpose is a
claim about coverage. Now:

- **the split is by `errno`, not by a list of directory names.** A macOS privacy
  container answers `EPERM` — the system refuses on policy and no `chmod` will
  change it — while a directory somebody could grant answers `EACCES`, and a
  mount that did not answer gives `ETIMEDOUT`. Measured 2026-10-18 over that
  home directory, by classifying every error the walk saw:

      EPERM      136   e.g. ~/.Trash: operation not permitted
      EACCES       1   e.g. …/Java-Updater/…/Version 17: permission denied
      ETIMEDOUT  106   e.g. …/CloudStorage/MacDroid-…/.Trash: fdopendir: timed out

  A name list would have inherited the blind spot of whoever wrote it and said
  nothing at all on Linux.
- ⛔ **a timeout is the one worth acting on, and it was the unexplained third.**
  The first version of this split had `EPERM` and `EACCES` only, so 106 of the
  243 fell into "another reason" — an unexplained number, which is what the
  whole change replaces. They were written up as *vanished* entries on the
  reasoning that a 7-minute walk crosses caches being deleted underneath it.
  **That guess was wrong.** They are a phone mounted over a network filesystem,
  and the conclusion is the opposite one: a vanished directory cannot hold
  anything, while one that timed out may hold everything and a later run may
  read it. The category that found this is the **example** now carried by
  "another reason": a bucket that only counts is the defect again.
- **a Trash among them is called out against the verdict.** The other refusals
  hold application data, and a checkout does not live in a Messages store — but
  a checkout moved to the Trash keeps its `.git/config` and its remote URL,
  which is exactly what this hunts. That one is a real gap, and it says so.
  There were **two** on the machine this was written for — `~/.Trash` and a
  phone's Trash under `Library/CloudStorage` — and the singular wording had
  been written before anybody counted.
- `--verbose` names them, so the number is auditable rather than merely printed.

The exit status is deliberately unchanged: a home directory always has
refusals, and failing on them would make the tool useless where it matters.
What changed is that the number now carries its reason.

| exit | |
|---|---|
| 0 | walked something, read all of it, found nothing |
| 1 | a credential is in a URL |
| 2 | usage |
| 3 | **found nothing and did not cover everything** — no checkout found, or one it could not read. Not "clean". A finding outranks it: a full `$HOME` scan here found 3 credentials *and* 21 checkouts it could not read, and answering only "inconclusive" would have buried the credentials. |

Exit 3 is not pedantry. On this machine `git` can be an Xcode stub that prints a
licence refusal and still exits 0, and a repository whose configuration comes
back empty is impossible — every one has `core.repositoryformatversion`. So an
empty answer is reported as unreadable, with whatever git said on stderr while
succeeding, which every caller that checks only the exit status throws away.

### `clean` reads back what it wrote

`clean` strips the userinfo, leaving `https://host/owner/repo` so git falls back
to the credential helper, and then **reads each value back out of git** before
counting it repaired. A repair that reports success without looking is how this
lasted three months.

    credentialed URLs: 2 before, 0 after

It is a dry run unless given `--write`, it is idempotent, and `--write` refuses
to default to `$HOME`: this machine has 2155 checkouts under it, and somebody
repairing one did not ask for the other 2154. The credential never reaches a
command line — only the CLEANED value is passed to git, which is why the rewrite
uses `--replace-all` on a key rather than any form that names the old value.

It rewrites any single-valued key whose VALUE is a credentialed URL, whatever the
key is called. That is not generality for its own sake: this started out
restricted to `remote.<name>.url` and `.pushurl`, and the first real scan found
three checkouts still carrying a token in `branch.<name>.remote` — which git
allows to be a URL — months after every remote URL on the machine had been
cleaned. A repair aimed at the key somebody thought of is a repair that leaves
the others.

Three findings it reports and will **not** repair, because each would be a guess:
a credential in the configuration KEY (`url.https://TOKEN@host/.insteadOf` is a
legal rewrite rule — where it should point instead is a decision), an scp-style
URL (dropping the user leaves `host:path`, which is ambiguous), and a key holding
more than one URL (`--replace-all` would collapse them).

## Prevention, and exactly where it stops

A push was already refused, by `git-pre-push-guard`, and that is where the first
two leaks here were caught. But **a push is not where the URL is written.**
`git clone https://TOKEN@host/o/r` writes it into `.git/config`, prints it on
that first fetch, and prints it again on every fetch afterwards. In this incident
there were three months between the clone and anyone looking.

Git has no pre-clone hook and no hook on a configuration write. The earliest a
hook can run at all is `post-checkout`, which git runs at the end of a clone —
after the clone, after the token has been printed once. `git-post-checkout-guard`
takes the credential out of the file at that moment, reads the value back, prints
its properties, and exits non-zero so the message has something to stop on.

**What that does not cover.** A guard whose limits are unstated is how this went
unnoticed for three months:

- `git clone --bare`, `--mirror` and `--no-checkout` run **no post-checkout hook
  at all**. Nothing catches those.
- `git fetch https://TOKEN@host/…`, `git pull <url>`, `git ls-remote <url>`:
  nothing is written to config, so no hook runs, and git may still echo the URL.
- `git remote add` and `git remote set-url` with a credential: git has no hook on
  a configuration write. Not covered until the next scan.
- A repository that sets its own `core.hooksPath` replaces the global one, and
  this stops applying there.
- Only the LOCAL configuration is read: a credential in the global config, in
  `~/.git-credentials` or in `.netrc` is not looked at.
- And it is remediation rather than prevention. By the time it runs, the
  credential has been on a command line and in git's output. **It must still be
  revoked.**

For every case above the barrier is detection on a schedule — `credscan scan`
exits non-zero, so cron or a launchd job gates on it — plus the push refusal that
was already here. That is the honest answer, and it is a weaker one than the
word "prevention" suggests. The only thing that removes the class of mistake is
never putting a credential in a URL: `gitpush` and a credential helper do the
same job with nothing to leak.

    # once a day, and it says something only when it finds something
    credscan scan >/tmp/credscan.log 2>&1 || mail -s "credscan" you < /tmp/credscan.log

`guard-bash` is the one barrier that is genuinely in front of the mistake: it
refuses a command line carrying a token before it runs, so `git clone
https://TOKEN@host/…` never executes. It covers only commands that go through
the agent harness, and nothing a person types in a terminal.

### And one case this list used to omit: these tools themselves

`guard-bash` asks `secretarg`'s question of commands the harness runs. Nothing
asked it of gitsafe. Six commands read the token — `ghscopes`, `ghnew`, `ghpkg`,
`ghmerge`, `ghrunner` — and an audit on 2026-10-10 found every one of them passing
it only to an HTTP helper. A reading is not a guarantee, and the pressure is real:
`actions/runner`'s `config.sh` takes the registration token as `--token`, which is
why `ghrunner` opens with twenty lines about avoiding it.

So it is enforced. `secretarg`'s `TestNoToolPutsTheTokenOnACommandLineOrInTheEnvironment`
parses every non-test `.go` file in the module and fails if an identifier holding the
value of `ghauth.Read` reaches an argument of `exec.Command`/`exec.CommandContext`,
`os.Setenv`, or an assignment to `.Env` — the whole subtree of each argument, so an
intervening `Sprintf` hides nothing. It also fails if it parsed too few files, or if
fewer than four of them hold a token, because a scan that reads nothing reports
nothing and passes.

**How to talk about a secret without holding it.** The pattern the rest of this
repository uses, and the one to copy elsewhere: `credurl.Finding` carries the shape,
the issuer's marker *from a fixed table*, the length, the first twelve hex digits of
a SHA-256, which half of the userinfo it sat in, and the host. That is enough to tell
two credentials apart, to recognise the same one in two places, and to confirm a
revocation covered the right value. None of it is the value.

## `guard-bash`, and why a written rule was not enough

The rule against a secret on a command line is in this README, in the machine's
instructions, and in a memory file. It was read, understood, and broken anyway:
the same operator typed

    curl -H "Authorization: Bearer $(cat ~/.github-token)" ...

about thirty times in one session, hours after re-reading the rule and writing
it down again. It reads as careful, because the secret is never typed. It is
not: the substitution runs first, so what reaches `execve` — and the process
list, and every log of what ran — is the token itself.

A rule that has to be remembered is a rule that will eventually be forgotten.

    # ~/.claude/settings.json
    {"hooks": {"PreToolUse": [{"matcher": "Bash",
      "hooks": [{"type": "command", "command": "guard-bash", "timeout": 10}]}]}}

### What it refuses, and what it must not

The decision is in `secretarg`, as a package, so it can be held to a table of
cases — and the half that matters most is the one it must **allow**:

    gh api repos/o/r --jq .full_name        # the tool holds its own credential
    { printf 'header = "A: '; tr -d '\n' < ~/.token; } | curl -K -
    wc -c < ~/.github-token                 # a property, never the value

A guard that refuses harmless commands is one people learn to work around, and
then it protects nothing at all. This machine has already had that happen to a
rule that matched the word `push` too broadly and refused `git stash push`.

The first version of this rule proved the point within five minutes: it refused
the command that was **writing the note about it**, because the prose quotes the
forbidden form. The fix is a distinction the shell already makes — the body of a
heredoc whose tag is quoted (`<<'EOF'`) is never expanded, so text that quotes
the form is not the form. An unquoted `<<EOF` does expand, and is still scanned.

### It fails open, on purpose

Input it cannot read means *no opinion*, not approval and not a block. A guard
that failed closed on its own bug would stop every command on the machine.

## A status that belongs to the wrong command

`guard-bash` refuses a command that reads an exit status the pipeline did not
produce. A pipeline's status is its **last stage's**, so this reports whether
`tail` succeeded, which it always does:

    go build ./... | tail -5 ; echo "status=$?"

On 2026-10-11 that shape was written **three times in one afternoon**, in three
spellings — after `go build | head`, after `go build | tail`, and after a fleet scan
piped into `tail -40`. Every one printed `status=0`: over a failed build, and over a
scan that had just found 350 carriers. There is a memory for it, and it had been
re-read between two of the three. That is the whole case for a hook over a note.

The rule names the **act** — reading a status the pipeline did not produce — not one
spelling of it, so `echo $?`, `code=$?`, `exit $?` and `if [ $? -ne 0 ]` are the same
refusal. A guard that named only the first would send whoever hit it to the second.

### The escape makes the command correct rather than merely permitted

    set -o pipefail

With `pipefail` the status **is** the pipeline's, so the command stops being wrong.
`${PIPESTATUS[0]}` is the other right answer, and running the command on its own is
the third. All three are named in the refusal: a guard that says no without saying
what to do instead gets worked around. `GITSAFE_ALLOW_PIPE_STATUS=1` is the
deliberate, loud way past it.

### What it must not refuse

    go build ./... ; echo $?             # no pipeline: the status is the command's
    set -o pipefail; a | b; echo $?      # the status is the pipeline's
    go build ./... | tail -5             # nobody read a status
    a | b && echo ok                     # a status USED, not read into a report
    a || b; echo $?                      # `||` is not a pipeline
    a | b && c; echo $?                  # $? is c's, and c is not a pipeline
    echo 'about a | b and then $?'       # single quotes do not expand

⛔ Double quotes **do** expand, so `echo "status=$?"` is the mistake itself and is
not excused — which is exactly the spelling that was typed three times.

### What it deliberately does not cover

The sibling mistake from the same afternoon is not decidable from a command line:
`| tail -40` on a report whose **body** is the answer threw away 350 lines and kept
the summary. A `tail` is right for a build log, where the end is the verdict, and
wrong for a census, where the end is the summary — and nothing in the text says which
one it is. That one stays a note, and the package says so rather than pretending to
it.

## A status recorded in the output and dropped from the exit status

The rule above ends by advising *run the command on its own and read its status*,
and `shellwork` further down says it in the shape people actually type:

    `head`/`tail` pipeline  ->  brief -n N [--head] -- <cmd>      (the exact line)
    any other pipeline      ->  redirect to a durable file, Read it on the NEXT call

Measured with `guardscan refusals` (168 h of transcripts, 14092 refused Bash
calls, 2589 followed by another refusal): the old advice named `/tmp`, which the
volatile rule refuses, so 1144 of 4945 pipeline refusals were retried and refused
again. A refusal now prints the corrected command; no rule was relaxed.
`guardscan refusals [--since 168h] [--examples] [--transcripts DIR]` prints the
cost per message (count, retry chain); an unreadable root or transcript is an
error, never "no refusals".

The earlier advice was right in principle and wrong in shape, and `guard-bash` taught it to itself:

    mutsweep -dir . -- go test ./... > $L 2>&1; echo "mutsweep rc=$?" >> $L

⛔ The status of the **compound** is the `echo`'s, which is 0 whatever the tool did.
In the foreground that costs nothing, because the file is read. Started in the
**background**, the compound's status is the only one the harness reports, and on
2026-11-22 it said so twice in twenty minutes:

| the notification | the file |
| --- | --- |
| `Full mutation sweep completed (exit code 0)` | `mutsweep rc=1` — **2 survivors** |
| `Wait for the budget … completed (exit code 0)` | `ratewait rc=1` TIMEOUT, then `prwait rc=3` **QUOTA — not a verdict** |

Both times the real answer was in the file, and both times reading it was a
decision rather than something that arrived. The notification is what arrives
*without being asked for*, and it said exactly what was hoped for.

This is **not** the rule above. `pipestatus` names `cmd ; echo $?` among the shapes
it must not refuse, and is right to: with no pipeline, the status `$?` holds really
is the command's. The defect is one level up — in what the **line** exits with — so
it is a rule of its own, and it is the only one here besides `volatile`'s redirect
half that reads `run_in_background`.

### There is no escape, because the program already existed

    brief -n 20 -- mutsweep -dir . -- go test ./...

`brief` runs the command, shows that much of its output, and exits with **its**
status. It was installed the whole time; what found it was not the memory but
`fleetverbs --match "exit status" --text`, and only with `--text`, since 128
`package main`s export no symbols. An escape would buy nothing but the defect,
which is the direction already recorded for `testrun` and `ghbyhand`.

### What it must not refuse, and why `&&` has to stay allowed

    cmd > f 2>&1; echo "rc=$?" >> f     # in the FOREGROUND: the file is read
    brief -n 20 -- cmd > f 2>&1         # the status is the command's
    cmd && echo "rc=$?"                 # `&&` short-circuits: a failure survives
    cmd > f 2>&1                        # nothing was discarded
    cd /d; export A=1; brief -n 9 -- cmd   # leading setup is not the command
    echo 'write about ; echo $? here'   # single quotes do not expand

### Any statement after the command, a plain read included (v0.65.0)

The first version refused only the status-recording idiom, and the hole was
measured the next night. `brief -n 40 -- go test ./... > $L 2>&1; grep -c "^ok" $L`
reported exit 0 while the suite was red: **any** later statement makes the line's
status that statement's. In the background, `bgstatus` now allows leading
environment setup (`export`, `cd`, `set`, `umask`, `VAR=...`), then exactly **one**
command; `&&` after it stays legal, `;`, `||` and a newline do not.

### `readback`: the same defect in the foreground

    priorart … > f 2>&1; brief -n 25 -- cat f      # exit: 0 — cat's — while priorart exited 2

That line manufactured a false defect report. `readback` refuses a statement that
redirects to a file (`>`, `>>`, `&>`; not `/dev/null`, `/dev/stdout`, `/dev/stderr`,
`&1`, `&2`) when a **later** statement on the same line names that file, unless that
later statement writes to it too (`a > f; b >> f`). `&&` is allowed, and a quoted
mention is not the form. Read the file on the **next** turn, or run the command under
`brief -n N -- <cmd>`. Like `bgstatus` it has no escape.

⛔ `&&` has to stay allowed, or the rule has no correct form and gets routed around:
`brief -n 5 -- a && brief -n 20 -- b` reports both statuses and stops at the first
failure. `||` is refused, and for the sharpest reason of the lot — it runs the report
exactly when the command **failed**, which is the case the status was wanted for.

### A backslashed quote does not end the quoting

Reading that rule off a command line needs one notion of *where a statement ends*,
and the repository had two. Measured at 21:29 on 2026-11-22, while this very rule
was being added:

    git grep -n "a\"\|b\"" -- f        # refused as a pipeline

zsh reads the whole pattern as **one argument**: inside double quotes `\"` is a
quote character and `\|` is a backslash and a pipe. `shellcmd.InsideQuotes` had
honoured that since it was written, and says in a comment that two notions of
"quoted" in one repository is what the package exists to prevent — while `Stages`
and `Statements` next door closed the quoting at `\"` and then met a bare `|`.
`InsideQuotes` had the complementary bug on the same byte: it **stepped over** the
escaped character and answered *not quoted* about an offset it never visited,
which is the one answer it must never give by accident.

All three honour the backslash now, a `git grep` with an escaped quote is in the
corpus as an `allow`, and a real `;` after a closing quote still separates — the
half that keeps the fix from being a hole.

## A branch started from a ref nobody refreshed

`git checkout -b work origin/main` reads as "branch from main". It branches from
whatever `origin/main` pointed at the last time this clone fetched — and in a
repository several sessions push to, that is a commit which stopped being main
some time ago.

⛔ **Nothing downstream says so.** The branch is created, the code builds, the
tests pass, the push succeeds and the pull request opens. The first thing that
objects is GitHub's **CONFLICTING**, after the build, the push, the pull request
and whatever CI ran against a base nobody is on. `guard-bash` refuses it at the
branch, which is the last moment it costs nothing:

```
git checkout -b work origin/main                      # refused
git fetch origin && git checkout -b work origin/main  # allowed
```

It happened **twice in one session with the lesson already written down between
the two** — once orphaning a documentation branch, once sending three pull
requests against a base Renovate had moved an hour earlier. That is the signal
that a note is not enough.

### The one heuristic, and why it is sound here

The rule cannot look at the repository: it is a pre-tool hook that receives the
command as **text**, with no clone to inspect and no network. So it asks whether
the same command also fetches.

In an interactive shell that would be a poor proxy — a person fetches, reads the
log, thinks, and branches three commands later. ⛔ But this guard hooks an
**agent's** tool calls, and an agent's commands are self-contained: each is
issued without memory of the shell state the last one left. On the session that
prompted the rule, every branch created correctly carried its own `git fetch` in
the same command, and every stale one had no fetch anywhere near it.

A **tag** is not a remote-tracking ref for this purpose, because a tag does not
move: `git checkout -b work v1.2.3` is reproducible whether or not the clone is
current, and is allowed. So are a branch from `HEAD`, a branch from a local ref,
and plain switching — `stalebase_test.go` asserts seventeen such commands are
**not** refused, because a guard that refuses ordinary work is one people learn
to route around, and the routing becomes habit.

## An amend of a commit that is already on main

`guard-bash` refuses a command containing `git commit … --amend` when the clone's
`HEAD` is reachable from `origin/<default branch>`
(`git merge-base --is-ancestor HEAD origin/<default>`), naming the commit, saying
it is already on the default branch, and suggesting a plain `git commit` and
`git log -1` (#149).

It happened twice (2026-11-16, 2026-11-18). A chained `git add && git commit &&
gitpush` was refused by another hook **before any part of the chain ran**; the
retry `… && git commit --amend --no-edit` then amended the merge commit of the
previous pull request. Both times it was caught only by reading `git show --stat`.

Unlike the textual rules above, this one asks git, resolving the clone the way
`volatile` does (`git -C`, an earlier `cd`, else the cwd). Every doubt allows:
no repository, no origin, no `origin/<default>`, an unborn `HEAD`, a git that
fails or takes over five seconds. It also allows an amend of an unpushed topic
commit, of a pushed but unmerged one (the author's own branch), a plain
`git commit`, an `--amend` inside a quoted message, and an amend that follows a
command that moves `HEAD` in the same chain (`git commit -m x && git commit
--amend`). `GITSAFE_ALLOW_AMEND_MERGED=1` as a prefix on the command says it is
meant. `amendmerged_test.go` builds real clones and asserts both sides of each
boundary; `FuzzCheck` runs in CI's fuzz smoke.

## A producer killed by its consumer

`guard-bash` refuses a pipeline that would kill the command whose work matters.
This is the **third** damage a pipe does, and it is separable from the other two:

| | what is lost |
|---|---|
| a status read after a pipeline | the verdict — guarded by `pipestatus` |
| `\| tail -40` on a census | the body of a report — a note, not decidable |
| **a producer killed mid-work** | **the work itself** — guarded by `sigpipe` |

A consumer that stops reading closes the pipe, and the producer dies of SIGPIPE
wherever it had got to:

```
timeout 400 go mod tidy 2>&1 | head -5
```

On 2026-09-06 that was run against a **third party's** repository,
`Polytechnique-IDCS/dashboard#20`, and the conclusion written down was "tidy
failed". Re-run without the pipe it exited 0, and `go build` and `go vet` were
green afterwards. `head` had returned after five lines and killed `tidy` in the
middle of its downloads. Nothing had ever been wrong — and the report had already
gone out.

### The consumer half is a question, not a list

Whether a program can return before its input ends is decidable, and nothing has
to be kept up to date:

```
head            returns after N lines or bytes, by definition
grep -q         returns at the FIRST match
grep -m N       returns at the Nth
```

while `tail`, `wc`, `sort`, `uniq`, plain `grep`, `grep -c` and a streaming `sed`
all have to read to the end before they can answer anything — so they abandon
nothing and go straight through.

That is the line that keeps this from being the undecidable case above:
`go build ./... | tail -5` **finishes the build** and is allowed; `go mod tidy |
head -5` does not and is not.

### The producer half is a list, and the package says so

"Does this command's completion matter?" is a question about what the program
does, not about its text, so it is answered by a named list — the build, fetch
and install commands this fleet runs (`go` minus its read-only subcommands,
`git clone/fetch/pull/submodule`, `make`, `docker`, `cargo`, `npm`, `pip`,
`wget`, `rsync`, and `curl` only when told to write a file).

A list inherits the blind spot of its own taxonomy: a producer nobody thought of
goes through in silence. That is the honest trade, because the alternative —
refusing every `| head` — would refuse `cat f | head` fifty times a day and be
worked around by lunchtime.

So these are allowed, and the allow table in the test is the longer half on
purpose:

```
cat f.txt | head -5          a file can be read again for free
git log --oneline | head -20 a read-only producer abandons nothing
go list ./... | head -5      likewise
go build ./... | tail -5     tail reads to the end
go test ./... | grep -c PASS so does grep -c
```

### The escape, and what the refusal says instead

`GITSAFE_ALLOW_SIGPIPE=1` in front of **one** command, for a producer that is
MEANT to be sampled rather than finished — a log follow piped into `head` is a
real thing to want.

The refusal names both stages and prints the form that keeps everything:

```
cmd > /tmp/out.txt 2>&1; head -5 /tmp/out.txt
```

which also keeps the command's own exit status, and keeps the rest of the output
for when five lines turn out not to be the answer.

### Measured, both directions

`hookcheck` grew four cases — one refusal and the three allowances that stop the
rule from being a nuisance — and it was run against both binaries:

```
v0.10.0 as installed    guard-bash is wrong on 1 of 23
                        a producer killed by its consumer  refuse  allow ←
with this change        guard-bash is right on all 23
```

Ablations, each of which compiles: making `head` not count as an early exit turns
**9** refusals red and leaves every allowance green; making every producer count
turns **11** allowances red and leaves every refusal green. Neither half of the
table is blind.

## Work the shell should not be doing

`guard-bash` refuses a command that **processes** rather than invokes: a
pipeline, a shell loop, `awk`/`sed`/`perl`/`python` doing the work, or a commit
message taken from stdin instead of a file.

The rule is not new. It is the second section of this machine's own
instructions — *"No awk, sed, shell, python or perl — write the tool in Go …
Bash only invokes tools … no pipes, loops"* — and that file says of itself that
*"The user has had to ask for"* it repeatedly.

### One session is the whole argument

On **2026-10-18** the same operator, in the same hours, met both kinds of rule:

| rule | where it lived | what happened |
|---|---|---|
| a status read after a pipeline | **a guard** (`pipestatus`) | refused at 09:35, could not be worked around |
| no pipes, loops or interpreters | **a written file**, read three times, agreed to twice | broken for twelve hours |

What the unenforced one cost, in that single session:

- a measurement that walked **669** files where a Go program walks **1003**;
- *"0 of 120 pins are ahead of their tag"* reported, where there are **8**;
- a whole pass reporting **zero** findings from a column offset — which is what
  a clean fleet looks like;
- a proxy error sorted to the end of a version list and published as a release;
- an exit status read from `tail` instead of from the command.

Five wrong answers, one cause. That is why it is here and not only written down.

### What it must not refuse, and that half is longer

This is the broadest rule in the repository, so the allow table is the bigger
one — a guard that refuses ordinary work gets switched off wholesale rather than
once:

```
go test ./...                       invoking a tool
go run ./internal/thing             the sanctioned way to process
go test ./... > /tmp/out.txt 2>&1   a REDIRECT is not a pipe, and
                                    redirect-then-read is what the rule asks for
git commit -F /tmp/msg.txt          a body in a file
gh pr create --body-file /tmp/b.md  likewise
grep -rn sed --include="*.go" .     an interpreter NAMED is not one RUNNING
echo 'never write a | b'            writing about a form is not that form
cat <<'EOF' … EOF                   a quoted heredoc is literal
```

#### One of those lines was only true in single quotes

⛔ **The guard refused this session's own work on 2026-10-31**: a note sent to
a peer about the cobra migration, called *"a shell loop"* because the sentence
contains the word *while* and, twenty words later, *do*.

The exemption was there — "writing about a form is not that form" — but the
helper behind it counted only `'`, so it held in `'…'` and not in `"…"`, while
`Stages` two files away has always read both alike. **Two notions of "quoted"
in one repository** is the thing `shellcmd` exists to prevent; its package
comment says exactly that about pipelines.

`shellcmd.InsideQuotes` is now the single answer for every rule that asks, and
it knows three things the old helper did not:

| | |
|---|---|
| both quote characters | so prose in `"…"` is prose |
| a substitution is not quoted | `$(…)` and `` `…` `` inside double quotes are **run** by the shell, so a loop in one is a loop |
| an unbalanced quote is not a quoted region | it answers *false* for every offset in one: a guard that is unsure must refuse, not allow |

Two more defects came out of the tests written for that one. A loop opened by a
**backtick** matched nothing at all, because the pattern starts a loop after
`[;&|(]` or whitespace and a backtick is none of those — `$(…)` was caught only
by the accident that `(` was already in the class. And the old helper searched a
*trimmed remainder* while counting quotes from the start of that remainder, so
after the first occurrence the parity came from the wrong place. Every match is
now judged, by the absolute offset of the **keyword** rather than of the whole
match: asking about the match meant asking about the separator in front of it,
which for a backtick loop is one byte before the substitution opens.

Measured, with `hookcheck` as the judge:

```
guard-bash v0.22.0, as installed    wrong on 2 of 48
this build                          right on all 48
```

One in each direction — the false refusal, and the backtick loop it allowed.

⛔ **And the first version of the corpus row for the false positive was allowed
by both guards.** It said only *"while go test stays green"*, with no `do` after
it, so the pattern never matched and the row witnessed nothing. A case that
passes for a reason other than the one it is named after is not a case.

### `guardscan` — asking the whole record instead of the last annoyance

Both of those false refusals were found the same way: somebody tripped over one
mid-task. That is a bad way to find them, because the usual response is not a
report — it is a workaround, and then the rule keeps its defect and loses its
authority.

So `guardscan` puts the commands this machine *actually runs* to every rule
`guard-bash` enforces. It reads the Claude Code transcripts and **runs
nothing**: every rule is a pure function of the command text, which is what
makes a corpus this size usable at all. Commands are printed through `redact`,
the same way the guards print.

```
guardscan                      every transcript under ~/.claude/projects
guardscan --rule stalebase     one rule
guardscan --escaped            only where somebody reached for the escape
guardscan --why                under each example, what the rule says it matched
guardscan --full               each example whole, newlines and all
```

⛔ **`--why` and `--full` exist because a count is not a diagnosis.** An example
line is one truncated line, and in a long command the match is almost never in
the prefix that fits. Reading the truncated examples of the literal-backtick
rule's 5 050 refusals, the first conclusion drawn was that they were dominated
by `gh pr create --body "$(cat <<'EOF' …)"` — and a test written against that
shape *passed*, six times over, because the backtick was elsewhere in every
line. `--why` prints the rule's own account of the match, `--full` prints the
command whole, and the real cause was then found in one pass: see
[A backtick the shell evaluates](#a-backtick-the-shell-evaluates-where-prose-was-meant).

⭐ **The `--escaped` rows are the valuable ones.** A refusal somebody worked
around is a refusal they judged wrong *at the moment they were holding the
problem* — so each one is a candidate defect with a witness attached. Measured
2026-10-31 over **3 906 transcripts, 443 030 Bash commands, 416 762 distinct**:

```
GITSAFE_ALLOW_SHELLWORK    18
GITSAFE_ALLOW_DISCARD       8
```

Twenty-six, in four hundred thousand commands. Reaching for the escape is rare,
which is the good news; of the seventeen that are still refused with the prefix
in place, exactly **one class was the rule's fault**:

| what somebody escaped | runs | verdict |
|---|---|---|
| `ruby -v`, `/usr/bin/ruby --version > f` | 5 | ⛔ **the rule was wrong** — fixed |
| `sed -n '30,70p' f`, `awk 'NR>=16670…' f` | 5 | refused on purpose: that is what reading a file with an offset is for |
| `bash -c '…'`, pipelines | 6 | refused on purpose |
| `perl …` | 1 | refused on purpose |

**Asking a program its version is reading, not processing** — the doctrine this
rule enforces says so in as many words, *"invoking a program and looking at it
is not building a tool"*, and names `go version` as its example. An interpreter
invoked with nothing but `--version`, `-v`, `-V` or `--help` is now allowed, and
a redirection does not change that (`ruby --version > /tmp/v.txt` is still a
question; a redirect carries the answer away, it cannot carry code in). A
version flag is **not** a passport for the rest of the line: `ruby --version -e
'puts 1'`, `python3 --version script.py` and `ruby --version | head -1` are all
still refused, and `hookcheck` has a row for each direction.

⛔ **A scan that could not read must not report a clean machine.** Zero
transcripts, or transcripts whose shape it cannot parse, both exit non-zero and
say which — because "no false refusals" is exactly what a broken reader looks
like from outside. It reads both spellings of a tool call for the same reason:
the transcript format is not ours to pin.

Only the command word of a stage decides, or the guard would refuse every `grep`
for the rule's own text — including the ones in this README.

`GITSAFE_ALLOW_SHELLWORK=1` in front of **one** command is the escape, and it
exists because the breadth is real.

### It cost four of hookcheck's own cases, and that is said rather than hidden

Five cases in `hookcheck`'s corpus were `allow` and are now `refuse`: they were
written to prove that `pipestatus` and `sigpipe` do not over-refuse, and they
contain pipes. Nothing is lost by flipping them, because the discrimination they
were written for lives in `pipestatus_test.go` and `sigpipe_test.go` in exactly
those forms; this corpus tests the **wiring**, and a case whose verdict now comes
from a third rule still tests that. `hookcheck` is what caught the four
duplicates left behind while editing it.

```
v0.14.0 as installed    wrong on 8 of 32
with this change        right on all 32
```

## Discarding uncommitted work

`guard-bash` refuses a command that throws away what exists only in the working
tree. There is no reflog for a file that was never committed.

It happened three times here, in three spellings, and the written rule stopped
none of them: `git checkout -q -- .` slipped into a chain that prepared a commit
and erased the fix, leaving only the untracked test — the commit, the push and
the pull request were all green and the content was wrong; `git checkout <branch>
-- <file>` destroyed uncommitted tests twice in one session; and `git checkout
main` in a background watcher took an edit away with the branch it had just
deleted.

The rule names the **act**, not one spelling of it — `git checkout -- …`,
`git checkout .`, `git restore …`, `git reset --hard`, `git clean -f`. A guard
that refused only the first would send whoever hit it to the next one.

What goes through, because a guard that refuses ordinary work is one people learn
to route around:

```
git checkout -b a-branch     # switching and creating: git protects those itself
git checkout main            # and refuses when it would lose data
git restore --staged f.go    # unstages; the working tree is untouched
git reset --soft HEAD~       # moves the branch, keeps the tree
git stash push -- f.go       # the safe equivalent, which the refusal names
```

Writing *about* the forbidden form is not the forbidden form: the body of a
heredoc whose tag is quoted is never expanded, so a commit message or a note that
quotes it goes through. `GITSAFE_ALLOW_DISCARD=1` in front of one command is the
deliberate way past.

### An old revision written over uncommitted work

`git show main:f.go > f.go` discards the same way, and `git checkout -- f.go`
being refused is what leads there. On 2026-12-27 it replaced the uncommitted
version of a file with main's. `guard-bash` refuses it when git answers that
`f.go` holds changes that are not staged, also through a pipe, `tee`, `>|` or a
`cd` earlier in the command:

```
git show main:f.go > f.go            # refused while f.go is modified
git show main:f.go > f.go            # goes through when f.go is clean or staged
git show main:f.go > ../old/f.go     # goes through: a file git does not track
```

A state git cannot give is a refusal that says so, not a pass. What the rule
does not judge: any writer but `git show` and `git cat-file` (`cp` and `mv`
included), an append with `>>`, an untracked file, a path held in a variable
other than `$HOME` and `$PWD`, and a command inside `sh -c`. The escape is the
same, `GITSAFE_ALLOW_DISCARD=1`.

## A backtick the shell evaluates where prose was meant

`guard-bash` refuses a backtick the shell would run, and the reason is that a
backtick means two different things to two different readers. To anybody reading
a sentence it is a code fence. To the shell it is a command substitution. The two
collide in exactly one place — prose typed into a command — and the collision is
**silent**: the text is sent, the tool answers success, and the words are gone.

Measured on this fleet, in one session, three times:

```
agentsync tell peer "the eighth was `brandcheck -org` in brand-complete.yml"
```

The shell ran `brandcheck -org`, spliced its usage error into the message, and
`agentsync` answered `told … 0` — because storing a string always succeeds. Two
handovers reached their peers mangled and two commands that were never meant to
run, ran. **The third occurrence was inside a message explaining the first two.**

⛔ The lesson was written down after the first one and recurred twice, which is
this fleet's own test for when a note has to become a refusal: before the spend,
not after it.

The rule is narrow because the question is decidable. A backtick inside **single**
quotes is literal and allowed; a backtick anywhere else — bare, or inside
**double** quotes — is a substitution and refused. Double quotes do not stop one,
which is the half that surprises people, and `shellcmd.Classify` knows it.

⛔ And a single quote inside double quotes is an **apostrophe**, not quoting, so
`"see '`+"`x`"+`'"` still substitutes. That one was in the allow table until `sh`
was asked:

```
$ sh -c 'echo "see '"'"'`echo RAN`'"'"'"'
see 'RAN'
```

The rule was right and the test case was wrong, which is the only way round that
costs nothing to find.

What it allows, which is the half that keeps a guard from being worked around:
single quotes (`'…`x`…'`), prose in a file (`git commit -F msg.txt`,
`gh pr create --body-file b.md`), the modern `$(…)` form, an escaped `` \` ``, a `#` comment, `$'…'`, a backtick inside single quotes inside
`$(…)`, and a quoted heredoc (its tag may hold a hyphen). `GITSAFE_ALLOW_BACKTICK=1`
in front of one command is the escape — for that statement only, not the ones
after a `;`, `&&`, `|` or newline — for a deliberate substitution typed in the old form — though `$(…)` is
the one-character answer to almost all of that, and it cannot be mistaken for a
code fence by a reader, which is the whole reason the old form is a trap.

It does **not** try to know intent. "Code fence or substitution?" is not
answerable from the text, so it refuses every backtick the shell would evaluate,
including a deliberate one. The trade is cheap in the direction that matters: a
deliberate substitution rewrites to `$(…)` and is better for it, while a code
fence that slipped through is a message whose words are gone and whose tool said
success.

### ⛔ A parenthesis in the prose, and 5 050 refusals

Released, the rule was then put to `guardscan` — which is what `guardscan` is
for, and what was not done before merging it. Over **4 346 transcripts and
554 998 Bash commands** it answered:

| the rule | refused |
| --- | --- |
| as released | **5 050** |
| after this fix | **539** |

The whole of that difference was one reading, and not in this rule at all.
`shellcmd.Classify` carried a doubt about a `)` inside a heredoc body within
`$( … )`: bash looks for the closing `)` before it reads the heredoc, so a `)`
in the body *can* end the substitution early, and unsure refuses. The doubt is
real — the fuzz corpus holds a seed in which a `case x in x)` pattern inside a
quoted heredoc body does end the substitution, and bash runs the backtick after
it — but the doubt was stated about **any** `)`. So a PR body or commit
message passed as `--body "$(cat <<'EOF' … EOF\n)"` whose prose contained an
ordinary pair of parentheses read as *code* from that byte on, and every
backtick after it read as live. The form this rule's own advice prescribes for
prose was the form it refused.

**What separates the two cases is balance, and the shells were asked rather than
reasoned with.** A `)` the body itself opens with a `(` ends nothing in zsh,
bash or dash; a `)` with no `(` of its own can. The doubt now covers exactly the
unbalanced case, plus every *expanded* body.

### ⛔ And a `(` bash never sees must not be counted

The first version of that balance test counted a `(` wherever it appeared, and
an independent review of the pull request broke it in one move. bash finds the
closing `)` by scanning the characters, and that scan **skips quoted spans and
comments**. A `(` inside one is a `(` bash never sees, so the `)` after it looks
matched here and ends the substitution there — and everything past it, which
this package had just declared a quoted heredoc body, is live code. A **false
allow**, the dangerous direction, and the inputs are ordinary English:

```
--body "$(cat <<'EOF'
don't do this (it's wrong) and run `…` instead
EOF
)"
```

`don'` … `(it'` is one span to bash, the `(` is hidden inside it, and the `)`
after `s wrong` ends the substitution. bash 3.2.57 runs that backtick. Four such
classes were found — an apostrophe, a single-quoted `(`, a double-quoted `(`, a
`(` in a `#` comment — and none of this package's own rows could have caught
them, because every row happened to be quote-free. A table is only as honest as
its own variety.

Two more readings came out of fixing it, both measured rather than argued:

- **An unterminated span ends nothing.** A scan that cannot close a span never
  reaches a `)` either. `bash -n` on the real PR body answers *"unexpected EOF
  while looking for matching `'`"* — a syntax error, in which nothing runs —
  while `zsh -n` accepts the same file. So an unterminated span is an allow,
  not the unsure case; prose has an odd apostrophe more often than not.
- **A `#` opens a comment only after whitespace or a newline** — narrower than
  the lexer's own word-start set. A fuzz run found a body beginning `;#case x in
  x)` in 44 seconds, where treating that `#` as a comment hid the `)`. bash was
  then asked for the boundary directly: `;#` and `|#` are *not* comments to it,
  while a `#` after a space or a newline is.
- **`$'…'` honours a backslash and `'…'` does not**, so the two end in
  different places — and the `$` must not itself be escaped, because `\$` is a
  literal dollar and the quote after it opens a *plain* span.

⛔ **Four false allows in one reading, and only one of them came from the
fuzzer** — because `FuzzOracle` mutates a whole command, so almost every input
is spent building the frame (`"`, `$(`, the heredoc opener) before a single body
byte can matter. So the witness changed rather than the design: `FuzzBody` fixes
the frame and fuzzes **only** the body, seeded with the rows the review and the
shells produced. It found the fourth defect — `\$'\')` — in 71 seconds, and then
ran 638 000 executions clean.

⛔ **Pruned in #156.** That whole reading modelled bash 3.2.57's scan for the `)`
of `$( )`, a shell that never runs these commands. `shellcmd` no longer scans a
quoted heredoc body for quotes, comments and parentheses (`scanClose` and its
helpers are deleted), `FuzzBody` and the tests that asserted bash 3.2's answers
are gone. The findings they recorded (#133, #136, #146, #153, #154) run the
backtick in bash 3.2.57 only; no shell beyond the one in use (zsh) is modelled,
so they are out of scope and **allowed**, not refused. `literaltick`'s
`TestBash32OnlyShapesAreAllowedSince156` records each verdict.

⛔ **What that scan models, named so it can be diffed:** bash's character search
for the `)` that closes a `$( … )`, which runs *before* the command inside is
parsed. Deriving it from `Classify` was tried and is wrong — `Classify` models
the **parser**, so it knows about heredocs, and a PR body that merely *talks*
about a heredoc has its `)` classed as body text while bash's scan ends the
substitution there. bash 5 replaced that scan with the real parser, which is why
bash 5 reproduces none of this and CI cannot judge it: the authority is the
shells on the machine, asked per syntax variant, in both directions.

⛔ **And the bash that answers depends on which bash you have.** The three
unbalanced cases are evaluated by **bash 3.2.57**, the one Apple ships and the
one on this machine, and are *not* evaluated by the bash on `ubuntu-latest`.
CI said so three minutes after the first push, because the first version of the
new test inferred its expectation from the shells it found — "nothing ran it
here, so the rule must allow". An absence on the shells that happen to be
installed is not evidence that no shell evaluates it, and a guard must refuse
what **any** shell would run. The table now states what the rule must do, and
the shells check that statement instead of making it.

⭐ **The fix moved four other rules, and three of those moves are recovered
misses.** Every rule strips quoted heredoc bodies through the same classifier,
so a body that was not recognised stayed in the command text and blinded them.
Measured against a drift control (the same binary twice over six minutes),
`ghbyhand` went **up** by 30 — and `--why` says what it now matches:

```
gh api repos/go-ansible/modules/pulls/9 -X PATCH -f body="$BODY"
gh api -X POST repos/go-embedded-ruby/ruby/pulls --input -
gh api repos/go-tex/engine/pulls -f title="engine: acmart two-column …"
```

Hand-typed GitHub writes, in `BODY=$(cat <<'EOF' … )` commands whose prose had
been splitting the statement list. Those are exactly what `ghbyhand` exists to
refuse, and it had been missing them.

⛔ **The oracle only asked one question, and it was the question that cannot see
this.** `TestTheRuleRefusesWhateverARealShellRuns` asks "did a shell RUN this
backtick?" and requires a refusal; it can only ever find a *miss*. An
over-refusal is invisible to it, and a guard is abandoned for over-refusing long
before it is abandoned for missing something. The converse is now a test too:
`TestTheRuleAllowsWhatNoRealShellRuns` — if no shell evaluates it, the guard
must not refuse — and it asks **zsh** as well, the shell that actually runs the
commands on this machine (the forward oracle still asks only bash and dash:
[#121](https://github.com/go-gitsafe/gitsafe/issues/121)).

⛔ **And the zsh it asks is the one that runs the commands** (#156). The Bash tool
starts `zsh -c 'source <snapshot> … && \builtin setopt NO_EXTENDED_GLOB
NO_BARE_GLOB_QUAL NO_BRACE_CCL NO_MAGIC_EQUAL_SUBST … && eval <command>'`, never
bash. The oracle runs zsh exactly so (`productionScript`), the setopt line is
pinned in `literaltick/testdata/production-wrapper.txt` and asserted by
`TestTheProductionWrapperIsPinned`, and `FuzzOracle` is judged by
that zsh alone: a backtick only bash 3.2 runs (#153, #154 and 35 other historical
inputs) is not a defect of the guard. The table tests still ask bash and dash.

⛔ **And the rule reads a small grammar, not the parse of a shell that never runs
it** (#156). `guard-bash` now decides a backtick with `literaltick.CheckFor`,
which takes the grammar from `$SHELL`: **zsh gets S+**, **bash gets strict S**,
anything else is refused. S is words, blanks, `; & | && || newline`, `< >`,
`'…'`, `"…"`, `\x`, `$name` and `$( … )` nested; S+ adds *quoted* heredocs
(`<<'E'`, `<<\E`, `<<"E"`, with or without `-`), whose body is prose. Anything
else — an unquoted `#`, `${`, `$((`, `$'`, a bare `(`, `case`, an unquoted
heredoc, an unclosed quote — makes a command with a backtick **uncertain, and it
is refused naming the construct**. S+ is sound for the zsh that runs commands
here (132 M fuzz execs and 1 000 random in-grammar programs, none ran a backtick
it allowed) and not for bash 3.2, whose scan for the `)` of `$( )` reads a heredoc
body; hence strict S for bash. Over 629 685 recorded commands the rule refuses
0.26 % where the older reading refused 0.10 % (`guardscan --rule literaltick`
against `--rule literaltick-legacy`). `plain/snapshot_test.go` reads the shell
snapshot the wrapper sources and fails if it sets a global alias or an option
that would move the grammar.

## Working trees in directories that are emptied

`guard-bash` refuses a command that would make a git working tree, or commit to
one, under a directory this machine empties: `/tmp`, `/private/tmp` (where the
Claude Code session scratchpad lives), `/var/folders` and `$TMPDIR`, `/dev/shm`,
`/run/user`. A clone there is the only copy of every commit made in it until it
is pushed.

The written rule failed five times. The last loss, on 2026-10-28, was a whole
branch — a dispatch package, a correctness fix and a 9 000-call golden file —
purged with the scratchpad before its first push.

```
git clone <url> [dir]          refused when dir (or ./<name>) is volatile
gh repo clone <repo> [dir]     likewise
git init [dir]                 likewise
git worktree add <path>        likewise
git commit                     refused in a working tree under a volatile dir
```

It reads the hook payload's `cwd`, follows `cd` and `git -C` inside the
command, and expands `~` and `$HOME`. What it does **not** refuse is what the
scratchpad is for: a redirected log, a build output, `git status` or `git log`
in a tree that is already there, and `/var/tmp`, which survives a reboot.
`GITSAFE_ALLOW_VOLATILE=1` in front of one command is the way past for a
throwaway repository meant to be thrown away.

### A background command's output

A redirected log is fine in the foreground, and not in the background: a command
started with `run_in_background` is long by definition, and its result has to
survive the turn. On 2026-11-11 `gotest ./interp … >
<scratchpad>/probe.txt 2>&1` ran for 64 minutes that way and its log was lost
when the session restarted, the sixth recorded loss to the scratchpad.

```
cmd > f   cmd >> f   cmd 2> f   cmd 1> f   cmd &> f   refused when f is volatile
cmd | tee f                                            likewise
-o f   -coverprofile f   -cpuprofile f   -memprofile f likewise (also -flag=f)
2>&1   > /dev/null   a durable f                       allowed
```

It uses the same directory list, the same `~`/`$HOME`/`$TMPDIR` expansion and the
same `cd` tracking as the rule above, and only fires when the hook payload says
`run_in_background` is true. The refusal names the path and suggests the
repository's own directory or `~/Library/Application Support/<tool>/`.
`GITSAFE_ALLOW_VOLATILE=1` in front of one command is the way past. `hookcheck`
asks it four extra questions with the flag set, and `guardscan` counts the
commands it would refuse if they had been backgrounded.

### `msgfile`: a message file in the shared scratchpad root

Parallel agents of one session share their parent's scratchpad root. Two of them
once collided there: one wrote a commit message to a file in the root, the other
ran `git commit -F` on it, and the wrong text reached a public pull request. The
command succeeded and nothing looked wrong, so `guard-bash` refuses the read
(`msgfile`, no escape):

```
git commit -F f   -Ff   --file f   --file=f   -aF f      refused when f is directly in
git tag    -F f   (the same spellings)                   .../claude-*/.../scratchpad/
git merge | notes | commit-tree  -F f   (the same spellings)         likewise
ghissue | ghpr | ghadvisory  --body-file f   (also --body-file=f, -body-file)  likewise
ghrel | ghrelease  --notes-file f   (also --notes-file=f)          likewise
orgedit  --body-file f  --commit-file f;  ghrepo  --description-file f         likewise
scratchpad/<subdirectory>/f   <clone>/.git/f   ~/Documents/VCS/GIT/localhost/...   allowed
```

THE ALLOWLIST RULE, fail closed (round 19). A reader (`git` with a `commit`,
`tag`, `notes`, `merge`, `commit-tree`, `rebase`, `submodule`, `bisect` or
`filter-branch` word, `git-commit` and the other dashed forms, `ghpr`, `ghissue`,
`ghrel`, `ghrelease`, `ghadvisory`, `orgedit`, `ghrepo`) that is given its
message-file option is allowed only as a top-level simple command: not behind a
wrapper (`env`, `watch`, `xargs`, `su -c`, `tmux`, a script of yours...), not in a
shell string, function or subshell, not in a pipeline into a shell. Elsewhere, a
reader with no file option among its words is allowed (`timeout 60 git commit -m x`,
`(cd d && git commit -m x)`). An unquoted expansion or brace list among a
reader's words is refused even with no file option (`git tag $V`,
`timeout 60 git tag $V`, `(git merge $B)`), because it may become other words:
quote it (`git tag "$V"`). That holds at top level, in a subshell, a function or
`sh -c`, and behind the wrappers the guard unwraps (`env`, `timeout`, `nice`,
`sudo`, `xargs`...); behind any other (`flock`, `watch`, `su -c`, `tmux`, a script
of yours) only a file option in the text is seen, so
`F='-F f'; flock /tmp/l git commit $F` passes: a stated limit. A glob
is refused in the same places, but only in a command the parser reads: one with a
`$`, a `{`, a backslash, a backtick, a character outside ASCII, a shell's name,
`eval`, `trap`, or both a git subcommand that may read a message and letters that
may be a file option (`F`, `fi`, `--f`). So
`git commit -m x *.go` passes, while `git commit -m x *.go && echo $?` and
`git commit -m fix *.go` are refused: name the files, or `git add` them first. The
text `git` is given by `-m` or `--message` is
not searched for an option when it holds a space and starts with an ASCII letter
(`timeout 60 git commit -m "refuse --file"`); one that starts with anything else, or
whose only blanks are newlines or tabs, is (`-m "--file is refused"`,
`-m "2 readers: -F"`), and is refused behind a wrapper, in a subshell or in a
function.
Every word is searched in a shell string (`bash -c "git commit -m 'refuse -F'"`),
behind a wrapper the guard does not unwrap (`flock /tmp/l git commit -m 'refuse
--file'`) and in the `--body` of a fleet tool behind any wrapper, in a subshell or in
a function: these are refused too. The file must be one literal word: no backslash, `$`, glob, `~`
or glued redirection; absolute and already clean (`Clean(p) == p`); and not
directly in a scratchpad root, whatever the case of its name (`SCRATCHPAD`,
`CLAUDE-501`: the default macOS volume ignores case). Quotes are read only around the WHOLE path, as the
word after the option (`--body-file "/Users/me/Library/Application Support/t/b.md"`).
A relative, `~` or `$VAR` path is refused, not resolved: write the absolute path.
Because an absolute path does not depend on the working directory, `cd` earlier in
the line changes nothing. A reader token with a file option anywhere else on the
line is refused with no path reconstruction, and an option the guard does not know
on a reader (an unknown or abbreviated long option, an unknown short one,
`git -c alias.x=...`, `--config-env` of an alias, `--exec-path=`) is refused: the
options of each subcommand are its own table, since `-s` is a flag of `commit` and
takes a value in `merge`. A function whose body is a reader with no file option
of its own (`g() { git commit "$@"; }; g -F f`) is not followed: a stated limit. Symlinks ARE
followed: a link from an allowed place into the root is refused. A file that does
not exist yet is judged by its directory; anything under
`~/Documents/VCS/GIT/localhost/` is allowed even below a `claude-*` directory. A
path over 4096 bytes is refused rather than resolved (resolution is costly and a
hook that times out lets the command through); so is a command needing more than
8 resolutions, 16 KiB of paths, 8 levels of nesting or 2 seconds. The command is
read by a real shell parser (`mvdan.cc/sh/v3`, zsh and bash dialects), never
scanned by hand: its tree is walked through substitutions, subshells, functions,
loops and case arms, and text that neither dialect parses is refused.
`eval`, `sh|bash|zsh|dash|ksh -c '...'` and a shell fed by a heredoc or a
here-string are re-parsed as commands of their own; quotes, `$'..'`, `$HOME` and
`$PWD` are read. For `git`, the global options before the subcommand are those of
`git help git` (2.54.0: `-c`, `-C`, `--git-dir`, `--work-tree`, `--namespace`,
`--config-env`, `--super-prefix`, `--attr-source`, `--shallow-file` with a value,
as the next word or after `=`; `-v -h -p -P`, `--paginate`, `--no-pager`, `--bare`,
`--no-literal-pathspecs`, `--list-cmds=g`, the `--*-pathspecs` and the other
no-value options); any other option before the subcommand is refused when a
reader word follows, since its arity is unknown. A shell
that reads its script from a pipe, a redirection or the terminal (`echo ... | bash`,
`bash`, `sh -s`) runs text the guard cannot see and is refused; so is a shell
`-c` whose string cannot be located. `eval --`, `trap`, `env -S` and the wrappers
`env` (with its valued options, also clustered: `env -iS`, `sudo -Eu`), `xcrun`,
`arch` and `caffeinate` are read. A shell option shape the guard does not know
(a bash long option with one dash, an option name glued to its letter, an unknown
long option with a value) makes it read every operand as text, so the `-c` string
is not missed; command names are folded to lower case, since the default macOS
volume ignores case (also for a name outside ASCII, such as the long s of `ſh`).
`ash`, `rbash`, `mksh`, `yash`, `busybox sh` and `fish -C`/`--init-command` are
read like the other shells. One memory budget (64 MiB, `MaxMemory`) is charged by
every word, `$PWD` copy, `cd`/`pushd`/`env -C` directory and nested script; by
128 bytes (`WordCost`) for each word that splitting an argument may give, before
it is split, and 16 (`WordByteCost`) for each byte of it, since judging a word
copies it, both twice when a brace list makes the words be read again; by 48 more
(`FedCost`) for each blank of a here-string or a here-document that `xargs` or the
commands of a compound may read, and for each word of it that a command run by
`xargs` copies; by the text `env -S` runs, before it is joined; and the parser's tree is charged at 420 bytes per script byte (the measured worst is
405, for `a;` repeated), plus 3 KiB per `$` outside single quotes and 12 KiB per
reading of a script; a command that exceeds it is refused ("build more than ...
bytes"). The threshold is about 155 KiB of text, less 3 KiB per `$`, once the
command holds any of the bytes that send it to the parser. A nested text (eval,
`sh -c`, trap, a heredoc fed to a shell) is read once per depth and directory,
not once per dialect of the level above, and the memory the two dialects build is
added, not overlapped: seven nested `eval` words around 10 KB read in 2.9 MB
(222 bytes per input byte), where the work used to double at each level (355 MiB).
A parameter expansion is read from its node, never printed, so nesting costs
linear (32 KiB of `${a:-` nested allocates 5 MB, 152 bytes per byte). Nesting is
capped at 8 levels (`MaxDepth`): real commands use two or three. The budget
bounds the LIVE heap (a 150 KB script reached 53 MiB of memory from the system);
a test holds the TOTAL allocated under 2 x `MaxMemory` + 64 bytes per input byte
+ 8 MiB, on every shape measured, and the fuzz target asserts the same for any
input up to 64 KiB, with the nested-eval and nested-expansion shapes as seeds. A
command over 8 KiB that may name a message file or a shell is refused, not
parsed (bounded CPU and memory). A `git commit -m` or a quoted here-document
under 8 KiB, or an `echo` of single-quoted `$`, are read and pass. Each fail-open
below is a stated limit with its reason: #214 is an accident model (parallel
agents sharing a scratchpad root), not an adversary, and each case needs a
deliberate spelling. A command NAME that is a quote, an expansion or a glob may be
git, so it is refused when a git reader subcommand and a file option follow
(`$GIT commit -F f`); one that may be a fleet tool (`$TOOL create --body-file f`)
is not followed, because its value is only known at run time. A subcommand the
text does not give (`git "$S" -F f`), or written as a glob or a brace list
(`git {commit,-F,f}`), is refused when a file option is there: write it out. So is
an alias given through git's environment (`GIT_CONFIG_KEY_0=alias.c`, alone, after
`export` or after `env`). `GIT_CONFIG`, `GIT_CONFIG_GLOBAL` and
`GIT_CONFIG_SYSTEM` name a file, whose content is not read. The words `xargs`
reads from a here-string or a here-document are read with its command, also when
the command is among them (`xargs env <<< 'git commit -F f'`) or when they are
given to the compound command around it (`{ xargs git commit; } <<< '-F f'`); a
command around it that prints such a text is refused with it
(`{ cat; xargs git log; } <<< 'git commit -F f'`).
Those from a pipe, a file or a process substitution are not
(`echo "-F f" | xargs git commit`), nor those given to a call of a function that
holds the `xargs`, nor to a shell string that does (`bash -c 'xargs git commit'
<<< '-F f'`, `eval` and `env -S` too), nor those an expansion hides (`<<< "$X"`), nor those
another program than `xargs` reads (`parallel git commit <<< '-F f'`): a stated limit. Not followed either, each a deliberate
spelling: a name and a subcommand that are both globs (`/usr/bin/gi* commi* -F f`),
a command and its subcommand in one variable (`C='git commit'; $C -F f`), a
reader's name glued to other characters inside a wrapper's argument
(`watch 'x:git commit -F f'`), and a brace list inside a name behind a wrapper
(`timeout 60 ghp{r,} edit 1 --body-file f`). A shell outside the list (versioned names such as
`bash-5.2`, `ksh93`) is not read: no such name exists on the machines this runs
on, and the path of a shell is read correctly. fish options spelled as a short
option in a cluster, an abbreviated long option or a second command option
after a first one are not read: fish is not installed on these machines (inferred,
not measured). A `cd` made inside `eval` text is applied to that text only, not to
the statements after it (a real shell keeps it): the nested reading cannot hand its
directory back without reading the text twice, and it needs a deliberate spelling.
The parser's own stack is not in `MaxMemory` (the parser recurses one level per
nested construct), and no lexical count of the depth is a root bound: quoted,
escaped or commented closers, `${a:-)}` and operator chains (`a|a|a...`) each
got round one. The ROOT bound is the size of the text: a level of the tree
costs at least a byte or two, so a command over 8 KiB (`MaxCommand`) that may
name a message file or a shell is refused (put long text in a file). The cap is
applied in `check`, the one function that builds a parser, so it holds for EVERY
text read, not the typed command only: an `eval`, `trap`, `sh -c`, here-document,
here-string, `env -S` or `fish -C` text, which the walk grows by substituting the
directory (up to 4096 bytes) for each `$PWD`, is refused over 8 KiB too (a 4 KB
command had reached a tree depth of 19,985 and 62-78 MiB that way). A test
checks the source of the module (go/types over every non-test file of every
package, not a count per file): the shell parser's constructor, its type and its
methods may be named only inside the body of `check` (an alias, a dot import, a
function value, a package-level variable, a method value or expression, a helper
in any file, a type argument of a generic all count and are refused), where
`NewParser` and `Parse` each appear once, and only as a call (`NewParser(...)` and
`.Parse(...)`: `pp := syntax.NewParser(...).Parse`, a second reader kept as a value,
is refused); `check` may be named only by `Check` and by its own loop, as a call,
never as a value (`recur = check`) and never from a closure; no other package of the shell module
(`shell`, `interp`, ...) is imported, and the package imports neither `reflect`,
`unsafe` nor `plugin` and holds no `go:linkname`. The test is run against 37
sabotaged trees (among them the aliases `recur = check`, the inline recursion in
place of the queue, and `Parse` taken as a value) and must be red on each. A runtime
test hands `check` a nested text over the cap and one grown by `$PWD`: a second
reader without the 8 KiB cap makes it red. What it does not cover: code that reaches
the parser without Go source naming it (assembly, a replaced dependency); that
needs a review. The nested texts are
queued while a text is walked and read after that walk returns, so the stack of
one call is the deepest level's, not the sum of up to 8 levels; a MUTANT test
builds the package with the nested text read inside the walk again and runs the
stacking shapes (the reviewers' prefix, pipe and operator chains, 4 to 8 levels),
which must exceed the stack bound (16.8 to 64 MiB measured; of the 121 stacking
shapes 29 are admitted and measured, the other 92 are refused before parsing). The
bound is applied through `ulimit -v` on linux only: on darwin `setrlimit` of the
address space fails ("invalid argument") and the test discards that error, so the
child runs there with the measure alone and no kernel limit; the refusal message
prints exact bytes ("stacks N bytes, over the bound of M bytes"). A command under
8 KiB is also refused when a nested text grows over it (`cd` and `$PWD`); the
round-14 fable review measured 46,118 compositions under 8 KiB that this now
refuses (its measurement, not re-measured here). COST, measured on real tool calls: of 343,178
Bash commands of the main sessions 468 (0.14 %) are over 8 KiB and are now refused,
and 1,145 of 924,413 calls (0.12 %) counting subagents; every one carries a
here-document, the largest is 53,639 bytes, and in the last two weeks 9 of 219,619,
since files are written with an editing tool. Exempting the literal quoted
here-document body from the cap was considered and NOT done: the body of
`sh <<'EOF'` is the shell's program, and padding a command is the bypass the cap
exists to close, so the refusal is kept and the message says what to do. A text
with more than 512 openers `( [ {` in all (`MaxNest`, never decremented) is
refused. A test walks the tree the real parser builds for every admitted shape
(each reviewer's, closed and open) and asserts it within the bound, with a control
that goes red without the guard; the bomb test asserts the stack the runtime took
(under 16 MiB: the worst is 8 MiB on an idle machine and 12 MiB on a loaded one,
and the mutant reaches 16.8 MiB or more), the peak resident set of one child per admitted shape
(the nested-level ones and the fable review's reserved-word chain class included;
worst 60 MiB over 30 runs on a loaded machine, test binary included; asserted
under 120 MiB, twice the worst) and of the sum of all shapes in one process
(41-49 MiB; under 100 MiB). A command name longer
than 255 bytes (`MaxName`) is refused: the volume may take such a name, no tool
has one.
`ghadvisory --body-file` is read like `ghissue`'s; `ghmerge` takes
no file.
`source` / `.` are NOT refused (activating a virtual environment is a normal
command): a stated limit. The parser is built when the command can involve a
message file (a reader subcommand with `-F`/`--file`, `--body-file`,
`--notes-file`, `--commit-file`, `--description-file`, a git alias given on the
command line, a nested shell, `eval`, `trap`) or holds any `$`, `{`, `\` or backquote (so that a
name spelled by an expansion is not missed); other commands are not parsed. Aliases, shell
functions defined elsewhere, the contents of a script file (`sh script.sh`,
`source f`), a message given by a stdin redirection or a `cat` pipe,
`-m "$(cat ...)"` and a script produced by a substitution are not followed, nor
is an option held in a variable (`O=-F; git commit "$O" f`) or the zsh glob
qualifier that evaluates a string. Not covered: a file read by redirection, and
`git commit -t f` (a template opens in an editor, and git aborts a commit that
leaves it unchanged). Write the message under your
own clone's `.git/` (`git rev-parse --git-dir`) or a directory only you use.

### The newest rule was the one `hookcheck` never asked about

On 2026-10-31, `grep -c volatile cmd/hookcheck/main.go` printed **0**. The rule
with the freshest scar — five losses, the last a whole branch — had shipped in
v0.20.0, and the table that prints *"right on all 32"* had never put a question
to it. That number was a verdict about a smaller table than the guard, and
nothing said so: a corpus going quiet about a rule reads exactly like a rule
with nothing to say.

Twelve cases now cover it, seven refused and five allowed, each
destination-explicit so the answer does not depend on where `hookcheck` runs:

```
v0.19.0 against the new cases    wrong on 7 of 44    (it predates the rule)
v0.20.0, as installed            right on all 44
```

The five allowed ones are the half that keeps the rule usable — a durable clone,
a durable worktree, `/var/tmp` (which survives a reboot and is deliberately not
in the list), the escape, and `git status` in a tree that is already there.

And the gap itself is now a gate. `TestEveryRuleGuardBashRunsFiresOnThisCorpus`
reads the **import block of `cmd/guard-bash/main.go`** — a list written in a test
has to be remembered, an import cannot be forgotten — and fails when a rule the
guard runs is one no case in the corpus makes answer. It carries its own planted
positive: over an **empty** corpus every rule must read as unasked, or the
measurement cannot see the absence it exists for.


### `ghbyhand`: the instruction file authorises `gh`, and that was the hole

The standing rule reads *"Bash only invokes programs (go, git, gh, gitpush,
ghmerge, ghrelease, ghnew, agentsync…)"*, which is leave to type any `gh`. On
2026-11-08, posting **one comment on one issue** cost two refusals and a round
trip to the user:

```
gh issue comment 282 --body-file report.md              refused
gh api repos/o/r/issues/282/comments -F body=@report.md refused
ghissue go-zpkg/zbk 282 --body-file report.md           posted, first try
```

`ghissue` was already installed and purpose-built — it takes the body from a
**file** and the token from a **file**, sent only in a header, which is why it
is the shape that gets through. *"Look for an existing tool first"* was written
in that same instruction file and in a memory whose whole subject is that the
tools have homes now. Neither fired, because nothing **ran** them: at the moment
of typing, the thought was "post the comment", not "audit the toolbox". That is
this repository's own test for when a lesson becomes a refusal.

It also costs more than a retry. `gh` is a general-purpose write primitive, so
each hand-written spelling is judged on its own and two equivalent ones can
differ: in that same session `gh api -X PATCH …/pulls/443` went through while
`gh api …/issues/282/comments` did not. A fleet program has **one** name, which
can be allowed once.

```
gh issue comment / pr comment   →  ghissue <owner/repo> <n> --body-file <file>
gh issue close / reopen         →  ghissue … --close --reason completed / --reopen
gh pr merge                     →  ghmerge <n>, or ghrelease <n> <tag>
gh repo create                  →  ghnew -public|-private <name>
gh issue create                 →  ghissue <owner/repo> --new --title <t> --body-file <file>
gh api … /issues/<n>/comments   →  ghissue …   (write methods only)
gh api … /repos/<o>/<r>/issues  →  ghissue … --new   (write methods only)
```

#### A write with no program is refused too, and the refusal asks for one

Until 2026-11-08 the rule refused only the acts in that table, and let every
other write through on the grounds that *"a refusal that cannot say what to do
instead is one that gets worked around"*. What got worked around was the rule:
`gh issue create` — the one tracker write with no program — went through by hand
three times in one session, under an instruction that every GitHub write goes
through a fleet program. The operator's answer is the rule as it stands now:
**refuse, and ask for the tool to be added.**

So the rule no longer lists what to refuse; it lists what to **allow** — the
reads — and refuses everything else. A write it has no program for is refused
with `ghbyhand.MissingTool`: *do not type it by hand, tell the user which act is
missing, and ask for a program in go-fleettools/fleettools*. `ghissue --new` is
the first program written that way (go-fleettools/fleettools#209).

What it does **not** refuse is the half that decides whether the rule survives:
every `gh` read — `issue view`, `pr checks --watch`, `run watch`, `run list`,
`repo clone`, `release download`, `search …`, `api rate_limit`, `api
…/check-runs`, a GraphQL **query** (gh POSTs it, and it is still a read), `api
-X GET … -f q=…` — plus `gh pr create --body-file`, which is how a pull request
is opened here, and the two commands that only write the **local** git config,
`auth setup-git` and `repo set-default`. A repository flag before the noun (`gh
-R o/r pr checks 1`) is read through. A read it does not know is a false
refusal, and a row to add to `readVerbs`.

`guardscan --rule ghbyhand` over the whole record (496 527 commands) is what
found the `-R` form and the local-config commands before this shipped. What it
still refused there were real writes with no program, by number of runs:
`gh workflow run` (768), `gh run rerun` (745), `gh release create` (509), `gh pr
edit` and `gh api -X PATCH …/pulls/<n>` (437 + part of 1 737), `gh pr close`
(188), `gh run cancel`, `gh issue edit`, `gh pr update-branch`, `gh release
edit`, `gh pr ready`, `gh repo fork`, `gh secret set`, `gh repo edit`, `gh pr
review`. Each was a program to write, not a command to type — and the operator's
rule is exactly that: *"si un outil manque à la flotte, on l'ajoute"*. They were
written the next day in go-fleettools/fleettools, and the refusal now names them:

```
gh issue edit                        →  ghissue <o/r> <n> --edit …
gh pr edit|close|reopen|ready|
   update-branch|review, api PATCH
   …/pulls/<n>                       →  ghpr <o/r> <n> <verb> …
gh pr ready --undo                   →  ghpr <o/r> <n> draft
gh workflow run / run rerun|cancel   →  ghrun <o/r> dispatch|rerun|cancel …
gh release create                    →  ghrelease (it creates; --release-only for a tag)
gh release edit|upload|delete        →  ghrel <o/r> <tag> edit|upload|delete …
gh repo fork|edit|rename|archive|
   delete|sync, gh secret set        →  ghrepo <o/r> <verb> …   (destructive verbs need --confirm)
```

What is left with no program — `gh issue delete|transfer`, `gh label create`,
`gh run delete`, `gh secret delete`, raw `gh api` writes elsewhere — is still
refused with the request for one.

⛔ Two details were measured rather than assumed. A write needs no `-X`: `gh api
<path> -F body=@file` is a POST because a field was given, which is the form
that was actually typed, so a field-bearing call to a comments collection counts
as a write. And GitHub serves a pull request's comments from the **issues**
path, which is why one rule covers both.

Eighteen cases went into `hookcheck` on the day the rule shipped — six refused,
twelve allowed — so the paragraph above about the newest rule being the one the
table never asked about does not become true a second time.

There is **no escape**. v0.37.0 advertised `GITSAFE_ALLOW_RAW_GH=1`, which could
never fire — the hook runs before any shell, so the prefix reaches it as text —
and it was removed rather than repaired (#93). A refusal here means the program
is what to run, or the program is what to write.

### `ghbyhand` refuses `gh` READS that `ghget` answers (2026-11-28)

`gh` authenticates with its own login (the keyring, or `GH_TOKEN` in the
environment), not the fleet's token file, so a read made with it can answer
`404`/empty for a resource the fleet's token sees. `ghget`
(go-fleettools/fleettools, v0.187.0) is a GET-only client that reads the token
ONLY from `--token-file` (default `~/.github-token`). Refused, naming the
`ghget` call: `gh api <path>` (GET), `gh issue list|view`, `gh pr list|view|checks`,
`gh run list|view`, `gh workflow list|view`, `gh release list|view`,
`gh repo view|list`, `gh label list`, `gh org list`, `gh cache list`,
`gh ruleset list|view`; and `gh pr create`, naming `ghpr <owner/repo> create`.
A `--watch` form still names `prwait`. Left allowed until `ghget` has a shape
for them (issues filed): `pr diff|checkout|status`, `issue status`,
`run download`, `release download`, `repo clone`, `search` (not code), GraphQL
queries, `secret|variable list`, `auth`.

### `ghbyhand` also refuses GitHub code search, a read

`gh search code`, `gh api search/code` (with or without a leading slash, `-X GET`,
`-f q=…`, or the query in the URL) and `curl`/`wget` to
`api.github.com/search/code` are refused. It is the one read refused here,
because its empty answer cannot be told from a negative: on 2026-11-24
`gh api search/code -f q="A11yElements repo:o/r"` returned `total_count 0` for a
symbol that was on `main` at `view.go:889`. Code search answers about an **index**
that lags and promises no coverage, so its zero is an answer not obtained. The
refusal names the replacement: `git fetch`, then `git grep -n <pattern>
origin/main` in a clone under `~/Documents/VCS/GIT/localhost` (a shallow clone
there if none exists). `gh search issues|prs|repos|commits` and
`gh api search/issues` stay allowed: they read the tracker. No escape.


## `guard-read` and `secretpeek`: a file's name says nothing about its content

`guard-bash` rule 5 (`secretarg`) is NAME-based: it fires on a command
substitution over a file called token, secret or `.pem`. On 2026-11-26 a
subagent wanted a URL, ran a plain `cat` on a harmlessly named GARM
`cli-config.toml`, and printed an admin JWT into the transcript; on 2026-10-04
a token file had gone out through `awk`. Neither name looked like a secret.

`guard-read` opens the file itself (regular files only, the first 1 MiB), scans
the content, and refuses when it finds a secret. It judges two tools:

- **Read**: the `file_path`.
- **Bash**: the file operands of a program that displays content (`cat`, `head`,
  `tail`, `less`, `bat`, `grep`/`rg` unless `-c -q -l -L`, `sed` unless `-i`,
  `awk`, `jq`, `yq`, `strings`, `xxd`, `od`, `base64`, `diff`, …) and a `< file`
  redirect. Globs are expanded (64 files at most).

Known credential paths are refused whatever the content (`~/.config/garm-ci/`,
`clouds.yaml`, a `.pem` that holds a private key, `~/.github-token`, `~/.ssh/id_*`).
The refusal names the file and the KIND, never the value, and points to the
safe alternative:

    secretpeek ~/.config/garm-ci/cli-config.toml            # keys, classes, no values
    secretpeek --key base_url ~/.config/garm-ci/cli-config.toml

Install in `~/.claude/settings.json` as a PreToolUse hook with matcher
`Read|Bash` and command `guard-read`.

### It fails open, and says so

A file it cannot read is allowed, with a line on stderr (`content NOT checked`):
a refusal is not a verdict about a file never seen. What it does NOT cover:
`ssh host cat file` (the file is not here to open), a path built at run time
(`cat $(…)`), a pager started interactively, and the Grep tool.

[Fuzzed](secretread/secretread_test.go): the content scanner, the format readers
and the shell-operand reader. Every test secret is assembled from fragments, so
the test files are not refused when a session reads them.

## GitLab: `glscopes` and `glci`

The first look at a GitLab token on this machine printed it. The token file was
expected to hold `PRIVATE-TOKEN: <token>`, it held the bare token, and a format
check that printed "the header name" printed the token. Worse, the masking that
should have caught it did not: GitLab's routable tokens end in
`.<version>.<length+crc>`, and the shape stopped at the first dot, leaving the
end of the token in clear. Both are fixed here, once, in `glauth` and `credurl`.

A token lives in a file and goes nowhere but a request header:

    ~/.gitlab-token-<host>      one per GitLab instance, e.g. ~/.gitlab-token-plmlab.math.cnrs.fr
    ~/.gitlab-token             the fallback

The file may hold the bare token or a `PRIVATE-TOKEN: <token>` line. Both
commands find the instance and the project from the clone's `origin` remote, and
refuse a remote URL that carries a credential rather than repeat it.

    glscopes read_api            may the token for this clone's instance read the API?
    glci                         the pipeline of the current branch
    glci -watch '!3'             wait for merge request !3's pipeline to finish

`glci` exit statuses are part of its interface: 0 success, 1 failed or canceled,
3 not finished (a `manual` job included), 4 **no pipeline**, 2 usage or refusal.
A refusal says which one it was: 401 is the token (revoked, expired, another
instance), 403 a scope or a role, and 404 may be a private project the token's
account cannot see — GitLab answers 404 rather than 403 there.


### `waiveenv`: a waiver or skip variable, in any position

Any assignment of an upper-case variable ending in `_SKIP`, `_WAIVE` or `_WAIVER`
is refused by `guard-bash`, with no escape: after `cd X &&`, behind `env`, `sudo`,
`timeout`, in a subshell, `bash -c`, `eval`, `$(...)`, or after `export`. A parse of
the command does it, because `permissions.deny` wildcards are matched after Claude
Code strips leading assignments, and did not fire on `cd X && VAR=1 gitpush ...`
(measured 2026-11-22, four commands). Quoted mentions, comments, quoted heredocs and
words after the command word (`echo VAR=1`) are not assignments. When a gate is
wrong, fix it or file it with `ghissue`.

### `sshweak`: ssh with its checks turned off on the command line

ssh, scp, sftp and `rsync -e "ssh ..."` are refused by `guard-bash`, with no escape,
when the line sets `StrictHostKeyChecking` to no/off/accept-new, points
`UserKnownHostsFile` or `GlobalKnownHostsFile` at `/dev/null`, turns on
`PasswordAuthentication` or `KbdInteractiveAuthentication`, lists `password` or
`keyboard-interactive` in `PreferredAuthentications`, forwards the agent
(`ForwardAgent`, `-A`), uses `sshpass`, or assigns `SSH_ASKPASS` / `SSH_ASKPASS_REQUIRE`.
Option names are case-insensitive; `-oX=Y`, `-o X=Y` and `-o "X Y"` all count, in any
position (after `&&`, in `bash -c`, behind `sudo`/`env`). A `-o` on the command line
overrides `~/.ssh/config`, so only a parse of the command can refuse it (measured
2026-11-22). An unknown or changed host key means stop and report to the user.
