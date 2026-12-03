// Package ghbyhand answers one question: does this command change state on
// GitHub by hand, when the fleet already has a program that does it?
//
// # Why it exists
//
// Measured on 2026-11-08, in one session, posting one comment to one issue:
//
//	gh issue comment 282 --body-file report.md            → refused
//	gh api repos/o/r/issues/282/comments -F body=@report.md → refused
//	ghissue go-zpkg/zbk 282 --body-file report.md          → posted, first try
//
// Two refusals and a round trip to the user, for a tool that was already
// installed and purpose-built — it reads the body from a FILE and sends the
// token only in a header, which is why it is the shape that gets through.
//
// ⛔ A NOTE DID NOT STOP IT, AND THE NOTE WAS MINE. "Look for an existing tool
// first" was already written in this fleet's standing rules and in a memory
// whose whole subject is that the tools have homes now. It did not fire,
// because nothing ran it: at the moment of typing `gh issue comment` the
// thought was "post the comment", not "audit the toolbox". That is this fleet's
// own test for when a lesson has to become a refusal — before the spend,
// not after it.
//
// It also costs more than a retry. `gh` is a general-purpose write primitive,
// so each hand-written form is judged on its own and two equivalent spellings
// can behave differently: in that same session `gh api -X PATCH …/pulls/443`
// went through while `gh api …/issues/282/comments` did not. A fleet program
// has ONE name, which can be allowed once.
//
// # What it refuses, stated as the ACT
//
// Changing GitHub state with `gh`, at all. `gh` is for READS; the one write it
// keeps is `gh pr create`, the documented way a pull request is opened here.
//
// Two kinds of refusal, and the second is the one that closes the hole:
//
//   - a fleet program does that act: the refusal names it, with its real
//     argument shape (the table below);
//   - no fleet program does it YET: the refusal says so, and asks for one to be
//     written rather than for the act to be typed by hand.
//
// ⛔⛔ UNTIL 2026-11-08 THE SECOND KIND WAS AN ALLOW, and that was the hole.
// The rule refused only the acts in its table, so `gh issue create` — the one
// tracker write with no program — went through, three times in one session,
// under a standing instruction that every GitHub write goes through a fleet
// program. The operator's answer was the rule as it now stands: "on refuse et
// demande l'ajout d'un outil". A write with no program is not a reason to type
// it by hand; it is a missing tool, and the refusal is how it gets noticed.
//
// So the decision turned around: the rule no longer lists what to REFUSE, it
// lists what to ALLOW (the reads, below), and refuses everything else. A read
// it does not know is a false refusal, which is a row to add; a write it does
// not know is exactly what it is for.
//
// # What it does NOT refuse, and that half is the point
//
//	gh issue list / view               reads: the fleet has no quarrel with them
//	gh pr checks 443                   one-shot: a table, claiming nothing ahead
//	gh pr create --body-file b.md      how a pull request is opened here
//	gh api rate_limit                  a read, and free
//	gh api graphql -f query=…          a query is a read even though gh POSTs it
//	git commit -m "gh issue comment"   the words, not the act
//
// The last line is why this works on STATEMENTS and asks for `gh` in the
// command position: the phrase appears in commit messages and in prose about
// this very rule.
//
// # There is no escape, on purpose
//
// See the note above the rule table. A refusal here means one of two things:
// the fleet program is what to run, or this rule is wrong about that command
// and the allow list needs a row. Neither is solved by a prefix.
//
// # What it deliberately does not try to know
//
// Whether the fleet program would SUCCEED. This refuses the hand-written form
// on the grounds that a purpose-built program exists, not on a prediction about
// the API. If the program then fails, that failure is a defect in a Go program
// with a test, in a repository, under semver — which is the whole point of
// having one.
package ghbyhand

import (
	"strings"

	"github.com/go-gitsafe/gitsafe/shellcmd"
)

// ⛔⛔ THIS RULE HAS NO ESCAPE, AND IT HAD ONE FOR ONE VERSION.
//
// v0.37.0 shipped a `GITSAFE_ALLOW_RAW_GH` that could never fire. A PreToolUse
// hook runs BEFORE any shell, so an assignment written in front of the command
// reaches the guard as part of a STRING — nothing has been assigned, and
// os.Getenv is empty. `hookcheck` said so on the installed binary, after a
// green local suite: the escape row answered "refuse" where the corpus says
// "allow".
//
// The fix is not to make the assignment readable. `priorart` found a pushed
// branch with no pull request, `escape-honoured-as-a-prefix`, whose commit
// records the decision already taken:
//
//	The operator chose a different direction: make the commands that should
//	work work, rather than make a workaround work.
//
// So the escape is REMOVED rather than repaired. A rule that advertises a way
// past which opens nothing is worse than one that advertises none: the reader
// spends a turn on it and concludes the guard is broken. And an escape that
// cannot be satisfied is one to delete, not to prop up.
//
// What replaces it is the allow list. Anything this refuses that should work is
// a row to add — `--help` was the first, found the same way — or a fleet
// program to write. Both are better answers than a prefix.

// Advice is what to do instead, in general. A guard that says no without
// saying what to do gets worked around.
const Advice = "The fleet programs take the body from a FILE and the token from a " +
	"file, never from a command line: that is why they are the shape that is " +
	"allowed, and it is also the shape that cannot splice prose into an " +
	"argument. To find out whether a program already covers something, ask " +
	"rather than remember: `ls ~/.local/bin`, or `fleetverbs --match <word> " +
	"--cli ~/Documents/VCS/GIT/localhost/go-fleettools-fleettools` which reads " +
	"the source and answers \"does anything here already do X?\". If this refusal " +
	"is wrong about the command, that is a row to add to the allow list rather " +
	"than a prefix to type: there is deliberately no way past."

// rule maps a hand-written act to the program that performs it.
type rule struct {
	verb    string // the `gh` sub-command, e.g. "issue comment"
	act     string // what it would do, in words
	instead string // the fleet program, with its real argument shape
}

// rules is the whole table. Each `instead` is a program installed in
// ~/.local/bin, with the argument shape its own --help prints: a refusal that
// names a command nobody can run is worse than no refusal.
var rules = []rule{
	{"issue comment", "comment on an issue",
		"ghissue <owner/repo> <number> --body-file <file>"},
	{"pr comment", "comment on a pull request",
		"ghissue <owner/repo> <number> --body-file <file> (it handles both)"},
	{"issue close", "close an issue",
		"ghissue <owner/repo> <number> --close --reason completed"},
	{"issue reopen", "reopen an issue",
		"ghissue <owner/repo> <number> --reopen"},
	{"issue create", "open an issue",
		"ghissue <owner/repo> --new --title <title> --body-file <file>"},
	{"issue edit", "edit an issue",
		"ghissue <owner/repo> <number> --edit [--title T] [--body-file F] [--add-label L] [--remove-label L]"},

	// ⭐ The tools written on 2026-11-08/09 because this rule asked for them:
	// each act below was refused with MissingTool first (fleettools#211-#214).
	{"pr edit", "edit a pull request",
		"ghpr <owner/repo> <number> edit [--title T] [--body-file F]"},
	{"pr close", "close a pull request", "ghpr <owner/repo> <number> close"},
	{"pr reopen", "reopen a pull request", "ghpr <owner/repo> <number> reopen"},
	{"pr ready", "mark a pull request ready for review", "ghpr <owner/repo> <number> ready"},
	{"pr update-branch", "update a pull request's branch", "ghpr <owner/repo> <number> update-branch"},
	{"pr review", "review a pull request",
		"ghpr <owner/repo> <number> review --approve|--comment|--request-changes --body-file <file>"},
	{"workflow run", "dispatch a workflow",
		"ghrun <owner/repo> dispatch <workflow> --ref <branch> [--input k=v]"},
	{"run rerun", "re-run a workflow run", "ghrun <owner/repo> rerun <run-id> [--failed]"},
	{"run cancel", "cancel a workflow run", "ghrun <owner/repo> cancel <run-id>"},
	{"release create", "create a release",
		"ghrelease <pr> <tag> to merge and release (a nested Go module's tag is <dir>/vX.Y.Z), or ghrelease --release-only [owner/repo] <tag> for an existing tag"},
	{"release edit", "edit a release",
		"ghrel <owner/repo> <tag> edit [--title T] [--notes-file F]"},
	{"release upload", "upload a release asset",
		"ghrel <owner/repo> <tag> upload <file>... [--clobber]"},
	{"release delete", "delete a release",
		"ghrel <owner/repo> <tag> delete --confirm <tag>"},
	{"repo fork", "fork a repository", "ghrepo <owner/repo> fork [--org O] [--name N]"},
	{"repo edit", "edit a repository's settings",
		"ghrepo <owner/repo> edit [--description D | --description-file F] [--homepage U] [--topic T]; " +
			"for --enable-issues use ghrepo <owner/repo> issues enable|disable|status"},
	{"workflow enable", "enable a GitHub Actions workflow",
		"ghrepo <owner/repo> actions enable (also turns Actions on; a fork's workflows start disabled_fork)"},
	{"repo rename", "rename a repository",
		"ghrepo <owner/repo> rename <new-name> --confirm <owner/repo>"},
	{"repo archive", "archive a repository",
		"ghrepo <owner/repo> archive --confirm <owner/repo>"},
	{"repo delete", "delete a repository",
		"ghrepo <owner/repo> delete --confirm <owner/repo>"},
	{"repo transfer", "transfer a repository to another owner",
		"ghrepo <owner/repo> transfer <new-owner> [--name N] --confirm <owner/repo>"},
	{"repo sync", "sync a fork with its upstream", "ghrepo <owner/repo> sync [--branch B]"},
	{"secret set", "set an Actions secret",
		"ghrepo <owner/repo> secret-set <NAME> --value-file <0600 file>"},
	{"pr merge", "merge a pull request",
		"ghmerge <number>, or ghrelease <number> <tag> to merge and tag it"},
	{"repo create", "create a repository",
		"ghnew -public|-private <name>"},
	// `gh pr create` was the one write gh kept; `ghpr create` does it with the
	// body from a file and the privacy and bit-parity gates.
	{"pr create", "open a pull request",
		"ghpr <owner/repo> create --head <branch> --title <title> --body-file <file> [--base-branch B] [--draft]"},
}

// readRules are `gh` READS that ghget answers, from the REST endpoint each one
// calls. A read here is refused, and the refusal prints the call to type.
//
// ⛔ ONLY A VERB WHOSE REPLACEMENT IS RELEASED GOES HERE (ghget, fleettools
// v0.187.0). The reads gh answers from no REST endpoint (pr diff, checkout,
// clone, downloads, auth, gist, project, search, GraphQL, `pr status`, `issue
// status`, extension, config, alias, attestation) stay in readVerbs until ghget
// grows the shape: they are filed as issues, not silently omitted.
var readRules = []rule{
	{"issue list", "list issues", "ghget repos/<owner>/<repo>/issues?state=open --paginate [--field a.b]"},
	{"issue view", "read an issue", "ghget repos/<owner>/<repo>/issues/<number> [--field state]"},
	{"pr list", "list pull requests", "ghget repos/<owner>/<repo>/pulls?state=open --paginate"},
	{"pr view", "read a pull request", "ghget repos/<owner>/<repo>/pulls/<number> [--field head.sha]"},
	{"pr checks", "read a pull request's checks",
		"ghget repos/<owner>/<repo>/commits/<sha>/check-runs (to WAIT use prwait)"},
	{"run list", "list workflow runs", "ghget repos/<owner>/<repo>/actions/runs"},
	{"run view", "read a workflow run", "ghget repos/<owner>/<repo>/actions/runs/<id> (jobs: …/<id>/jobs)"},
	{"workflow list", "list workflows", "ghget repos/<owner>/<repo>/actions/workflows"},
	{"workflow view", "read a workflow", "ghget repos/<owner>/<repo>/actions/workflows/<id>"},
	{"release list", "list releases", "ghget repos/<owner>/<repo>/releases --paginate"},
	{"release view", "read a release", "ghget repos/<owner>/<repo>/releases/tags/<tag>"},
	{"repo view", "read a repository", "ghget repos/<owner>/<repo> [--field default_branch]"},
	{"repo list", "list an owner's repositories", "ghget orgs/<org>/repos --paginate [--field name]"},
	{"label list", "list labels", "ghget repos/<owner>/<repo>/labels --paginate"},
	{"org list", "list your organisations", "ghget user/orgs --paginate [--field login]"},
	{"cache list", "list Actions caches", "ghget repos/<owner>/<repo>/actions/caches"},
	{"ruleset list", "list rulesets", "ghget repos/<owner>/<repo>/rulesets"},
	{"ruleset view", "read a ruleset", "ghget repos/<owner>/<repo>/rulesets/<id>"},
}

// waitRules are READS that are allowed in general and refused in their WAITING
// form. They are not writes, and that is the point: this rule's other rows are
// about changing GitHub by hand, and these are about a command that answers
// BEFORE THERE IS ANYTHING TO JUDGE.
//
// ⛔⛔ THE COMMENT THIS REPLACES CALLED IT "the documented way to wait", AND
// THAT SENTENCE IS WHY THE MISTAKE KEPT HAPPENING. `gh pr checks --watch` was
// in the read list with that note, and the machine's CLAUDE.md prescribed it,
// so using it was COMPLIANCE rather than carelessness. Measured on
// go-zpkg/zbk#447, 2026-11-09, twice within one hour on one pull request:
//
//	first head    exit 0, and commits/<sha>/check-runs held `failure test`
//	second head   exit 0, and all 24 checks were still `conclusion: null`
//
// The second is the worse one: nothing was wrong, the run was simply not over,
// and the exit status said it was. Those are the third and fourth recorded
// occurrences; `gh run watch` has its own, from 2026-10-25, written into
// prwait's own --help — "it returned three times while the run was still in
// progress, and each time the conclusion read next did not exist yet".
//
// ⛔ ONE-SHOT STAYS A READ. `gh pr checks 443` prints a table and claims
// nothing about the future, so it is honest and is not refused; only --watch
// is. A refusal wider than the defect is how a guard earns its false positives
// (fifteen of them, in this fleet's record).
//
// `pr checks` and `run watch` therefore stay in readVerbs below, and this table
// is consulted FIRST: removing them there would turn a one-shot read into a
// MissingTool refusal the day somebody deleted a row here.
var waitRules = []struct {
	verb    string // the `gh <noun> <verb>` pair
	flag    string // the flag that turns the read into a wait; "" = the verb always waits
	act     string
	instead string
}{
	{"pr checks", "--watch", "wait for a pull request's checks",
		"prwait -repo <owner/repo> <number> — it refuses to call an unfinished " +
			"or empty list a pass, which is the whole difference"},
	{"run watch", "", "wait for a workflow run",
		"prwait -repo <owner/repo> !<run-id> — the sigil says it is a RUN, and a " +
			"run is judged by the same rule as any other check: not finished is " +
			"never a pass"},
}

// flagRules are writes whose program differs by FLAG. They are consulted before
// rules, because `gh pr ready --undo` matches the `pr ready` row and would
// otherwise be told to run `ghpr … ready`, which is the opposite act.
// `gh pr ready --undo` converts a pull request back to a draft (GraphQL
// convertPullRequestToDraft); ghpr has a verb for it since fleettools v0.181.0.
var flagRules = []struct {
	verb    string
	flag    string
	act     string
	instead string
}{
	{"pr ready", "--undo", "convert a pull request back to a draft",
		"ghpr <owner/repo> <number> draft"},
}

// MissingTool is what a refusal says when no fleet program does the act. It
// asks for the tool: the act is not to be typed by hand, and not to be dropped
// silently either.
const MissingTool = "no fleet program does this act yet. Do not type it by " +
	"hand and do not route around it: stop, tell the user which act is missing, " +
	"and ask for a program to be added to go-fleettools/fleettools (Go, cobra, " +
	"a test, body and token read from files) — then add its row to this rule's " +
	"table. If the command is in fact a READ this rule does not know, that is a " +
	"row for its read list instead."

// readVerbs is every `gh <noun> <verb>` this rule lets through, because it
// only READS GitHub (or reads it into a local file). Anything else is a write.
// `pr create` is the one write here, and it is here on purpose: it is how a
// pull request is opened in this fleet.
//
// `repo set-default` and `auth setup-git` write the LOCAL git config, not
// GitHub, so they are here too: `auth setup-git` has 164 runs in the record,
// and a refusal asking for a tool would be wrong about it.
var readVerbs = map[string][]string{
	"issue":       {"list", "view", "status"},
	"pr":          {"list", "view", "status", "checks", "diff", "checkout", "create"},
	"run":         {"list", "view", "watch", "download"},
	"workflow":    {"list", "view"},
	"repo":        {"list", "view", "clone", "set-default"},
	"release":     {"list", "view", "download"},
	"auth":        {"status", "token", "setup-git"},
	"ssh-key":     {"list"},
	"gpg-key":     {"list"},
	"label":       {"list"},
	"secret":      {"list"},
	"variable":    {"list", "get"},
	"cache":       {"list"},
	"ruleset":     {"list", "view", "check"},
	"gist":        {"list", "view", "clone"},
	"org":         {"list"},
	"project":     {"list", "view", "field-list", "item-list"},
	"extension":   {"list", "search", "browse"},
	"config":      {"get", "list"},
	"alias":       {"list"},
	"attestation": {"verify", "download"},
}

// readNouns are `gh` commands that read whatever follows them.
var readNouns = map[string]bool{
	"search": true, "status": true, "version": true, "help": true,
	"browse": true, "completion": true, "--version": true,
}

// Finding is why a command was refused. The zero value means nothing was found.
type Finding struct {
	// Match is the statement that matched, shortened for a message.
	Match string
	// Act is what that statement would do, in words.
	Act string
	// Instead is the fleet program that does it, or [MissingTool].
	Instead string
	// Missing is true when no fleet program does the act yet.
	Missing bool
	// CodeSearch is true when the refusal is GitHub code search, a read whose
	// zero is an answer not obtained (see codesearch.go): Instead is then a
	// replacement for a READ, not a fleet program.
	CodeSearch bool
	// Read is true when the refusal is a `gh` READ that `ghget` answers with the
	// fleet's token file: gh uses its own login, which lacks scopes the token
	// file has (admin:org), so a 403 from `gh` is not a verdict on the token
	// (2026-11-28, four organisations). Instead names the ghget call.
	Read bool
}

// Found reports whether this finding is a refusal.
func (f Finding) Found() bool { return f.Instead != "" }

// Why names the act, for a caller that prints it.
func (f Finding) Why() string {
	if f.CodeSearch {
		return "it would " + f.Act
	}
	if f.Read {
		return "it would " + f.Act + " with gh's own login instead of the fleet's token file, and `ghget` reads it with the right token"
	}
	if f.Missing {
		return "it would " + f.Act + " by hand, and no fleet program does that act yet"
	}
	return "it would " + f.Act + " by hand, and the fleet has a program for that act"
}

// missing is the refusal for a write no program covers.
func missing(st, act string) Finding {
	return Finding{Match: short(st), Act: act, Instead: MissingTool, Missing: true}
}

func (f Finding) String() string {
	if !f.Found() {
		return ""
	}
	return "it matched " + f.Match
}

// Check says whether cmd changes GitHub state by hand where a fleet program
// covers the act.
func Check(cmd string) Finding {
	for _, st := range shellcmd.Statements(shellcmd.StripQuotedHeredocs(cmd)) {
		for _, stage := range shellcmd.Stages(st) {
			if f := checkStatement(stage); f.Found() {
				return f
			}
		}
	}
	return Finding{}
}

// checkStatement asks about one simple command.
func checkStatement(st string) Finding {
	words := command(st)
	if codeSearchFetcher(words) {
		return codeSearchFinding(st)
	}
	if len(words) < 2 || !isGH(words[0]) {
		return Finding{}
	}
	// ⛔ ASKING A COMMAND WHAT IT DOES IS NOT DOING IT, and this rule refused
	// `gh pr merge --help` until hookcheck said so: that row was already in the
	// corpus, for the sibling rules, and it is the kind of false refusal that
	// gets a guard deleted. Reading the documentation of the thing you are
	// being told not to run is exactly what someone does next.
	for _, w := range words[1:] {
		if w == "--help" || w == "-h" {
			return Finding{}
		}
	}
	words = dropGlobalRepo(words)
	if len(words) < 2 {
		return Finding{}
	}
	// Before the read list: `search` is a read noun and `gh api` without a
	// field is a read, and code search is the read this refuses (codesearch.go).
	// Before the read list: `search` is a read noun and `gh api` without a
	// field is a read, and code search is the read this refuses (codesearch.go).
	if codeSearchGH(words) || (words[1] == "api" && isCodeSearchPath(apiEndpoint(words))) {
		return codeSearchFinding(st)
	}
	if words[1] == "api" {
		return checkAPI(st, words)
	}
	if readNouns[words[1]] {
		return Finding{}
	}
	// Two words, because every verb in the table is `gh <noun> <verb>`.
	if len(words) >= 3 {
		pair := words[1] + " " + words[2]
		// FIRST, because both of these pairs are in the read list: a one-shot
		// `gh pr checks` is a read and only its --watch form is refused.
		for _, w := range waitRules {
			if w.verb != pair {
				continue
			}
			if w.flag == "" || hasFlag(words, w.flag) {
				return Finding{Match: short(st), Act: w.act, Instead: w.instead}
			}
		}
		for _, w := range flagRules {
			if w.verb == pair && hasFlag(words, w.flag) {
				return Finding{Match: short(st), Act: w.act, Instead: w.instead}
			}
		}
		for _, r := range rules {
			if r.verb == pair {
				return Finding{Match: short(st), Act: r.act, Instead: r.instead}
			}
		}
		for _, r := range readRules {
			if r.verb == pair {
				return Finding{Match: short(st), Act: r.act, Instead: r.instead, Read: true}
			}
		}
		for _, v := range readVerbs[words[1]] {
			if v == words[2] {
				return Finding{}
			}
		}
		return missing(st, "run `gh "+pair+"`, which is not a read,")
	}
	// `gh issue` alone prints the sub-command list: a read.
	return Finding{}
}

// hasFlag reports whether words carries flag, in either spelling gh accepts:
// `--watch` on its own, or `--watch=…`. A prefix match alone would answer yes
// to `--watchdog`, which is nobody's flag today and is exactly the kind of
// thing a guard is wrong about for years.
func hasFlag(words []string, flag string) bool {
	for _, w := range words {
		if w == flag || strings.HasPrefix(w, flag+"=") {
			return true
		}
	}
	return false
}

// checkAPI covers the raw endpoint. A call that does not write is a read and
// goes through; a write is refused, naming the program when one covers it.
//
// ⛔ A WRITE IS NOT ALWAYS SPELLED. POSTing to a collection needs no -X at all:
// `gh api <path> -F body=@file` is a POST because a field was given, which is
// documented gh behaviour and is exactly the form that was typed on 2026-11-08.
// So a field-bearing call counts as a write.
//
// ⭐ EXCEPT GraphQL QUERIES. `gh api graphql -f query=…` is a POST by
// construction, and reading through GraphQL is ordinary here; only a
// `mutation` changes state.
func checkAPI(st string, words []string) Finding {
	path := ""
	graphql := false
	for _, w := range words[2:] {
		if w == "graphql" {
			graphql = true
			break
		}
		if !strings.HasPrefix(w, "-") && strings.Contains(w, "/") {
			path = w
			break
		}
	}
	if graphql {
		if strings.Contains(st, "mutation") {
			return missing(st, "run a GraphQL mutation")
		}
		return Finding{}
	}
	if !writesAPI(words) {
		// ⛔ A READ, refused since 2026-11-28: `gh` answers with its own login,
		// which lacks admin:org, so `gh api orgs/<o>/actions/permissions/…`
		// said 403 in four organisations while ~/.github-token could read it.
		// ghget is GET-only, reads the token file and keeps absent (3) apart
		// from unread (4).
		p := apiEndpoint(words)
		if p == "" {
			return Finding{} // `gh api` with no endpoint reads nothing
		}
		return Finding{
			Match:   short(st),
			Act:     "read the GitHub API (`gh api` GET)",
			Instead: ghgetLine(p, words),
			Read:    true,
		}
	}
	switch {
	case isCommentsPath(path):
		return Finding{
			Match:   short(st),
			Act:     "comment on an issue or pull request",
			Instead: "ghissue <owner/repo> <number> --body-file <file>",
		}
	case isIssuesCollection(path):
		return Finding{
			Match:   short(st),
			Act:     "open an issue",
			Instead: "ghissue <owner/repo> --new --title <title> --body-file <file>",
		}
	case isPullPath(path):
		// The PATCH of a pull request body: 1 737 runs of `gh api` writes in
		// the record, most of them this one.
		return Finding{
			Match:   short(st),
			Act:     "edit a pull request",
			Instead: "ghpr <owner/repo> <number> edit [--title T] [--body-file F]",
		}
	case isPagesPath(path):
		// A *.github.io repository starts as a "legacy" Pages site; a workflow
		// that builds the content needs "workflow", set once (fleettools#238).
		return Finding{
			Match:   short(st),
			Act:     "change a repository's GitHub Pages site",
			Instead: "ghrepo <owner/repo> pages workflow",
		}
	case isTransferPath(path):
		// POST /repos/{o}/{r}/transfer moves a repository to another owner.
		return Finding{
			Match:   short(st),
			Act:     "transfer a repository to another owner",
			Instead: "ghrepo <owner/repo> transfer <new-owner> [--name N] --confirm <owner/repo>",
		}
	case isPVRPath(path):
		// PUT enables, DELETE disables; a GET never reaches here (fleettools#350).
		return Finding{
			Match:   short(st),
			Act:     "enable or disable a repository's private vulnerability reporting",
			Instead: "ghrepo <owner/repo> private-reporting enable|disable|status",
		}
	case isActionsEnablePath(path):
		// PUT .../actions/permissions turns Actions on; PUT .../actions/workflows/{id}/enable
		// enables a workflow a fork left disabled_fork.
		return Finding{
			Match:   short(st),
			Act:     "enable GitHub Actions or one of a repository's workflows",
			Instead: "ghrepo <owner/repo> actions enable|status",
		}
	case isRepoPath(path) && strings.Contains(st, "has_issues"):
		// PATCH /repos/{o}/{r} -F has_issues=true: a fork starts with issues off.
		return Finding{
			Match:   short(st),
			Act:     "switch a repository's issues tab on or off",
			Instead: "ghrepo <owner/repo> issues enable|disable|status",
		}
	case isBranchRefPath(path):
		// DELETE /repos/{o}/{r}/git/refs/heads/{branch}: ghbranch refuses the
		// default, a protected, an open and an unlanded branch before deleting.
		return Finding{
			Match:   short(st),
			Act:     "delete or move a remote branch",
			Instead: "ghbranch <owner/repo> delete <branch>... [--dry-run] [--force-unlanded]",
		}
	case isRunnerPath(path):
		// DELETE orgs/{o}/actions/runners/{id}: ghrunner remove reads the runner
		// first and refuses an online, busy or differently named one.
		return Finding{
			Match:   short(st),
			Act:     "remove a self-hosted runner registration",
			Instead: "ghrunner remove --org <org> --id <runner-id> [--name <name>]",
		}
	case isAdvisoryPath(path):
		// POST creates a draft, PATCH publishes or edits one (fleettools ghadvisory).
		return Finding{
			Match:   short(st),
			Act:     "create or publish a repository security advisory",
			Instead: "ghadvisory <owner/repo> --new ... | ghadvisory <owner/repo> publish GHSA-...",
		}
	}
	return missing(st, "write to the GitHub API")
}

// isBranchRefPath reports whether the path is one branch's git ref,
// repos/{o}/{r}/git/refs/heads/{branch...}.
func isBranchRefPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) >= 7 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "refs" && parts[5] == "heads"
}

// isActionsEnablePath reports whether the path is a repository's Actions
// permissions switch or one workflow's enable endpoint.
func isActionsEnablePath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch len(parts) {
	case 5:
		return parts[0] == "repos" && parts[3] == "actions" && parts[4] == "permissions"
	case 7:
		return parts[0] == "repos" && parts[3] == "actions" && parts[4] == "workflows" && parts[6] == "enable"
	}
	return false
}

// isRepoPath reports whether the path is a repository itself, the endpoint its
// settings are patched at.
func isRepoPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 3 && parts[0] == "repos" && parts[1] != "" && parts[2] != ""
}

// isRunnerPath reports whether the path is one self-hosted runner of an
// organization, orgs/O/actions/runners/{numeric id}. Repository runners are
// not here: ghrunner remove cannot delete them, and registration-token,
// remove-token and generate-jitconfig are not runner ids.
func isRunnerPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 5 || parts[0] != "orgs" || parts[2] != "actions" || parts[3] != "runners" {
		return false
	}
	for _, r := range parts[4] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return parts[4] != ""
}

// isAdvisoryPath reports whether the path is a repository's security-advisory
// collection or one advisory.
func isAdvisoryPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return (len(parts) == 4 || len(parts) == 5) && parts[0] == "repos" && parts[3] == "security-advisories"
}

// isTransferPath reports whether the path is a repository's transfer endpoint.
func isTransferPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 4 && parts[0] == "repos" && parts[3] == "transfer"
}

// isPVRPath reports whether the path is a repository's private vulnerability
// reporting switch.
func isPVRPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 4 && parts[0] == "repos" && parts[3] == "private-vulnerability-reporting"
}

// isPagesPath reports whether the path is a repository's Pages site, the
// endpoint its build type is set at.
func isPagesPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 4 && parts[0] == "repos" && parts[3] == "pages"
}

// dropGlobalRepo removes a repository flag written BEFORE the noun —
// `gh -R o/r pr list` — so the noun and verb are read where they are.
//
// ⛔ guardscan found it on the whole record before this shipped: 47 runs of
// `gh -R go-webengine/engine pr checks …` read as the verb "-R", which made
// every one of them a write with no program.
// The caller has already checked there are at least two words.
func dropGlobalRepo(words []string) []string {
	w := words[1]
	switch {
	case (w == "-R" || w == "--repo") && len(words) >= 3:
		return append([]string{words[0]}, words[3:]...)
	case strings.HasPrefix(w, "--repo=") || (strings.HasPrefix(w, "-R") && len(w) > 2):
		return append([]string{words[0]}, words[2:]...)
	}
	return words
}

// isPullPath reports whether the path is one pull request, the endpoint its
// title and body are edited at.
func isPullPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 5 && parts[0] == "repos" && parts[3] == "pulls" && parts[4] != ""
}

// isIssuesCollection reports whether the path is a repository's issue
// collection, the endpoint an issue is opened at.
func isIssuesCollection(path string) bool {
	p := strings.Trim(path, "/")
	parts := strings.Split(p, "/")
	return len(parts) == 4 && parts[0] == "repos" && parts[3] == "issues"
}

// isCommentsPath reports whether the path addresses an issue's or pull
// request's comment collection. GitHub serves a pull request's comments from
// the ISSUES path, which is the detail that makes one rule cover both.
func isCommentsPath(path string) bool {
	return strings.Contains(path, "/issues/") && strings.HasSuffix(strings.TrimRight(path, "/"), "/comments")
}

// writesAPI reports whether this `gh api` call would change state. An explicit
// method decides; without one, any field makes gh send a POST. With `-X GET`
// gh sends the fields as a query string, which is a read.
func writesAPI(words []string) bool {
	fields := false
	for i, w := range words {
		switch {
		case w == "-X" || w == "--method":
			if i+1 < len(words) {
				return isWriteMethod(words[i+1])
			}
		case strings.HasPrefix(w, "--method="):
			return isWriteMethod(strings.TrimPrefix(w, "--method="))
		case w == "-F" || w == "-f" || w == "--field" || w == "--raw-field" ||
			w == "--input" || strings.HasPrefix(w, "--field=") ||
			strings.HasPrefix(w, "--raw-field=") || strings.HasPrefix(w, "--input="):
			fields = true
		}
	}
	return fields
}

func isWriteMethod(m string) bool {
	switch strings.ToUpper(m) {
	case "POST", "PATCH", "PUT", "DELETE":
		return true
	}
	return false
}

// command returns the words of a simple command with leading VAR=value
// assignments dropped, so `GH_TOKEN=x gh issue comment` is still seen as gh.
func command(st string) []string {
	var out []string
	for _, w := range strings.Fields(st) {
		if len(out) == 0 && isAssignment(w) {
			continue
		}
		out = append(out, w)
	}
	return out
}

// isAssignment reports whether a word is a VAR=value prefix rather than the
// command. The `=` must not be first, so `=x` is a command name and not an
// assignment.
func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	return i > 0 && !strings.ContainsAny(w[:i], "/'\"")
}

// isGH reports whether a command word invokes the GitHub CLI, including by an
// absolute path.
func isGH(w string) bool {
	w = strings.Trim(w, `"'`)
	if i := strings.LastIndexByte(w, '/'); i >= 0 {
		w = w[i+1:]
	}
	return w == "gh"
}

// short is an excerpt of the statement, so a refusal can point at something
// without quoting a whole heredoc.
func short(st string) string {
	st = strings.Join(strings.Fields(st), " ")
	const max = 72
	if len(st) > max {
		return st[:max] + "…"
	}
	return st
}
