// Package shellwork answers one question: is this command DOING work the shell
// should not be doing?
//
// # Why it exists
//
// The machine's own instructions open with it, as their second section:
//
//	⛔ No awk, sed, shell, python or perl — write the tool in Go
//	Bash only invokes tools … no pipes, loops, awk/sed/python/perl
//	Edit files with the Edit and Write tools … Commit messages and PR bodies
//	go in a file written with Write (git commit -F, gh pr create --body-file)
//
// It was read three times in one session and broken all day, by an operator who
// had agreed to it in writing twice. The instruction file says so itself: "The
// user has had to ask for" this repeatedly.
//
// ⛔ AND THE SAME SESSION IS THE CONTROL. The one rule of this family that was
// already a GUARD — a status read after a pipeline, in [pipestatus] — refused
// that operator at 09:35 and could not be worked around. The rule that lived
// only in the instruction file was broken for twelve hours. Same day, same
// person, same file: one enforced, one not.
//
// What it cost, in that one session: a measurement that walked 669 files where
// a Go program walks 1003; a reported "0 of 120 pins are ahead of their tag"
// where there are 8; a whole pass reporting ZERO findings from a column offset,
// which is what a clean fleet looks like; a proxy error sorted to the end of a
// version list and reported as a release; and an exit status read from `tail`
// instead of the command. Five wrong answers, one cause.
//
// # What it refuses, stated as the ACT
//
// Processing data in the shell, rather than invoking a tool that does it.
//
//	awk sed perl python ...     an interpreter doing the work
//	for … do / while … do       a loop
//	a | b                       a pipeline
//	git commit -F -             a body on stdin rather than in a file
//	gh pr create --body-file -  the same
//
// # What it does NOT refuse, and that half is the point
//
//	go test ./...                        invoking a tool
//	go run ./internal/thing              the sanctioned way to process
//	go test ./... > /tmp/out.txt 2>&1    a REDIRECT is not a pipe, and
//	                                     redirect-then-read is what the
//	                                     instructions ask for
//	git commit -F /tmp/msg.txt           a body in a file
//	gh pr create --body-file /tmp/b.md   likewise
//	echo 'do not write a | b'            writing about a form is not that form
//	cat <<'EOF' … EOF                    a quoted heredoc is literal
//	git diff --name-only                 a tool with a flag that reads
//
// # The escape
//
//	GITSAFE_ALLOW_SHELLWORK=1
//
// in front of ONE command, which is an act rather than a setting. It exists
// because this guard is the broadest in the repository and a guard with no exit
// gets switched off wholesale instead of once.
package shellwork

import (
	"regexp"
	"strings"

	"github.com/go-gitsafe/gitsafe/shellcmd"
)

// Finding is why a command was refused. The zero value means nothing found.
type Finding struct {
	// Kind is the act, in the words of the rule it breaks.
	Kind string
	// Match is the text that showed it, so a refusal points rather than asserts.
	Match string
	// Instead is what to do for this particular kind.
	Instead string
}

// Found reports whether this finding is a refusal.
func (f Finding) Found() bool { return f.Kind != "" }

// Why names the act.
func (f Finding) Why() string {
	return "it does the work in the shell instead of invoking a tool: " + f.Kind
}

func (f Finding) String() string {
	if !f.Found() {
		return ""
	}
	return "it matched `" + f.Match + "`"
}

// Advice is the general remedy; Finding.Instead is the specific one.
const Advice = "Bash invokes tools; anything that PROCESSES goes in a small Go program " +
	"(`go run ./internal/<name>`), and files are edited with Write or Edit. " +
	"`GITSAFE_ALLOW_SHELLWORK=1` in front of one command is the escape."

// interpreters are the programs whose whole purpose here would be to do the
// work the rule reserves for Go.
//
// ⛔ A NAME LIST, AND IT INHERITS THE BLIND SPOT OF ITS AUTHOR — a sixth
// interpreter nobody thought of goes through. It is a list because the question
// "is this program a general-purpose text processor" has no structural answer,
// and these five are the ones the instruction file names.
var interpreters = map[string]bool{
	"awk": true, "gawk": true, "nawk": true,
	"sed": true, "gsed": true,
	"perl": true, "perl5": true,
	"python": true, "python2": true, "python3": true,
	"ruby": true,
}

// loop matches a shell loop, which is a program and belongs in Go.
//
// ⛔ THE BACKTICK IS IN THE PREFIX CLASS BECAUSE IT OPENS A SUBSTITUTION. A
// loop written as “ `while read -r l; do …; done` “ matched nothing at all
// — not because it was thought quoted, but because the character in front of
// `while` was not one this pattern would start a loop after. `$(…)` was caught
// only by the accident that `(` was already in the class. Found 2026-10-31 by
// a test written for the quoting fix next door, which is the second defect
// that one sentence turned up.
var loop = regexp.MustCompile(`(^|[;&|(` + "`" + `]|\s)(for|while|until)\s+[^;]*;?\s*do(\s|;|$)`)

// stdinBody matches a commit message or a pull-request body taken from stdin
// rather than from a file written with Write.
var stdinBody = regexp.MustCompile(`(--file|-F|--body-file)[\s=]+-(\s|$)`)

// Check says whether cmd does its work in the shell.
func Check(cmd string) Finding {
	// ⛔ Quoting a forbidden form is not the forbidden form: this package's own
	// documentation, a README and a commit message all have to be able to say
	// what not to write.
	cmd = shellcmd.StripQuotedHeredocs(cmd)

	for _, st := range shellcmd.Statements(cmd) {
		stages := shellcmd.Stages(st)
		if len(stages) > 1 {
			return Finding{
				Kind:    "a pipeline",
				Match:   strings.TrimSpace(st),
				Instead: pipelineInstead(stages),
			}
		}
		for _, stage := range stages {
			if f := inStage(stage); f.Found() {
				return f
			}
		}
	}
	// ⛔ EVERY MATCH IS JUDGED, AND BY THE OFFSET OF THE KEYWORD. Asking about
	// the whole match meant asking about its first character, which is the
	// separator in front of the loop -- for `` `while … done` `` that is the
	// backtick, one byte BEFORE the substitution opens, and so still inside the
	// quoting. The keyword itself is the thing the shell would run. Taking all
	// the matches rather than the first also means a loop written about in a
	// message cannot hide a real one later in the same command line.
	for _, loc := range loop.FindAllStringSubmatchIndex(cmd, -1) {
		if shellcmd.InsideQuotes(cmd, loc[4]) {
			continue // writing ABOUT a loop is not a loop
		}
		return Finding{
			Kind:    "a shell loop",
			Match:   strings.TrimSpace(cmd[loc[0]:loc[1]]),
			Instead: "a loop is a program: put it in a Go program and `go run` it",
		}
	}
	if m := stdinBody.FindString(cmd); m != "" {
		return Finding{
			Kind:    "a commit message or body read from stdin",
			Match:   strings.TrimSpace(m),
			Instead: "write the text to a file with the Write tool and pass its PATH",
		}
	}
	return Finding{}
}

// pipelineInstead builds the corrected command for a pipeline, ready to copy.
//
// ⛔ MEASURED: 4945 refusals in one week (guardscan refusals), 1144 of them
// retried and refused again. The old text said `cmd > /tmp/out.txt 2>&1` then
// "read it": /tmp is refused by the volatile rule, and "then read it" on the
// same line is refused by readback. The advice produced the next refusal.
// So: `head`/`tail` of one command is `brief`, and anything else is a redirect
// to a durable directory read on the NEXT turn with the Read tool.
func pipelineInstead(stages []string) string {
	const durable = "~/Documents/VCS/GIT/localhost/out-<topic>.txt"
	if len(stages) == 2 {
		if n, head, ok := headTail(stages[1]); ok {
			cmd := strings.TrimSpace(stages[0])
			flag := ""
			if head {
				flag = " --head"
			}
			return "this is `brief`: `brief -n " + n + flag + " -- " + cmd + "` prints the " +
				map[bool]string{true: "first", false: "last"}[head] + " " + n +
				" lines and exits with the command's own status"
		}
	}
	left := strings.TrimSpace(stages[0])
	return "redirect to a durable file: `" + left + " > " + durable + " 2>&1`, then read it " +
		"in your NEXT call with the Read tool (filter with Read offset/limit, or a Go program; " +
		"keep it out of the volatile dirs, and do not read it on the same line)"
}

// headTail parses `head`/`tail` with a plain count: -n N, -nN, -N, or none (10).
func headTail(stage string) (n string, head, ok bool) {
	w := strings.Fields(stage)
	if len(w) == 0 || (base(w[0]) != "head" && base(w[0]) != "tail") {
		return "", false, false
	}
	head = base(w[0]) == "head"
	n = "10"
	rest := w[1:]
	switch {
	case len(rest) == 0:
	case len(rest) == 1 && isCount(strings.TrimPrefix(rest[0], "-n")) && strings.HasPrefix(rest[0], "-n"):
		n = strings.TrimPrefix(rest[0], "-n")
	case len(rest) == 1 && strings.HasPrefix(rest[0], "-") && isCount(rest[0][1:]):
		n = rest[0][1:]
	case len(rest) == 2 && rest[0] == "-n" && isCount(rest[1]):
		n = rest[1]
	default:
		return "", false, false
	}
	return n, head, true
}

func isCount(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// inStage looks for an interpreter doing the work.
func inStage(stage string) Finding {
	words := strings.Fields(stage)
	for i, w := range words {
		// Skip what stands in front of the real command.
		if strings.Contains(w, "=") && !strings.HasPrefix(w, "-") {
			continue
		}
		switch base(w) {
		case "command", "env", "sudo", "nice", "time", "nohup", "stdbuf", "timeout", "xargs":
			continue
		}
		if interpreters[base(w)] {
			// ⛔ ASKING A PROGRAM ITS VERSION IS READING, NOT PROCESSING, and
			// the doctrine this rule enforces says so in as many words:
			// "invoking a program and looking at it is not building a tool",
			// naming `go version` as the example. `ruby --version` was refused
			// anyway, with the message "ruby doing the processing".
			//
			// ⛔ MEASURED by guardscan over 443,030 commands in the
			// transcripts: of the 26 times somebody reached for
			// GITSAFE_ALLOW_SHELLWORK or GITSAFE_ALLOW_DISCARD, 5 runs were
			// this -- `ruby -v`, `/usr/bin/ruby --version > f` -- and they are
			// the only class among them the rule should not have refused. The
			// others are a shell loop, `bash -c`, a pipeline, and `sed -n`/
			// `awk 'NR>=…'` reading a line range, which the Read tool does and
			// which this refuses on purpose.
			if versionQuery(words[i+1:]) {
				return Finding{}
			}
			return Finding{
				Kind:    base(w) + " doing the processing",
				Match:   strings.Join(words[i:min(i+3, len(words))], " "),
				Instead: "write it in Go and `go run` it; edit files with the Write or Edit tool",
			}
		}
		// Only the command word matters: `grep sed x` searches for the word.
		break
	}
	return Finding{}
}

// ⛔ THE `quotedOnly` HELPER THAT USED TO BE HERE IS GONE, and both of its
// faults are worth remembering. It knew only `'`, so this rule refused in
// double quotes what the pipeline rule next door allowed there — measured on
// this session's own work, where an `agentsync tell` message containing the
// English word "while" was refused as a shell loop. And it searched a TRIMMED
// REMAINDER while counting quotes from the start of that remainder, so after
// the first occurrence the parity was computed from the wrong place.
// [shellcmd.InsideQuotes] is now the single answer to "would the shell
// interpret something written here", for every rule that asks.

// versionQuery reports whether everything after an interpreter's name asks it
// what it is, and nothing else.
//
// ⛔ EXACTLY ONE ARGUMENT THAT IS NOT A REDIRECTION, and it must be one of the
// spellings of "say what you are". A redirection is skipped because that is how
// the answer gets somewhere readable -- `ruby --version > /tmp/v.txt` is still
// a question -- and skipping it is safe: a redirect cannot carry code to the
// interpreter, only its output away. Anything else, including `-e`, `-c`, a
// script path, or a version flag with a second argument beside it, is not a
// question and falls through to the refusal.
func versionQuery(args []string) bool {
	var asked []string
	for i := 0; i < len(args); i++ {
		if a := args[i]; strings.ContainsAny(a, "<>") {
			// A bare operator takes the next word as its target; one that
			// already carries the target, or `2>&1`, does not.
			switch a {
			case ">", ">>", "<", "2>", "&>":
				i++
			}
			continue
		}
		asked = append(asked, args[i])
	}
	if len(asked) != 1 {
		return false
	}
	switch asked[0] {
	case "--version", "-version", "-v", "-V", "--help", "-help", "-h":
		return true
	}
	return false
}

// base is the last path element, so /usr/bin/awk and awk read alike.
func base(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}
