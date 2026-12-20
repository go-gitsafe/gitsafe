package msgfile

import (
	"sort"
	"strings"
	"testing"
)

const (
	r22Shared = "/x/claude-1/scratchpad/m.txt" // directly in a scratchpad root
	r22Own    = "/srv/messages/m.txt"          // absolute, literal, outside it
)

// A file in the shared root is refused however the option before it is spelled.
func TestRound22SharedFilesAreRefused(t *testing.T) {
	m := r22Shared
	for _, cmd := range []string{
		// a negated option takes no value, whatever the option it negates takes
		"git commit --no-template -F " + m, "git commit --no-cleanup -F " + m,
		"git commit --no-author -F " + m, "git commit --no-date -F " + m,
		"git tag --no-local-user -F " + m + " v1", "git merge --no-squash -F " + m + " topic",
		// an option means what it means in THIS subcommand
		"git merge --squash -F " + m + " topic", "git merge -sort -F " + m + " topic",
		"git commit -s -F " + m, "git commit --squash HEAD -F " + m, "git merge -s ort -F " + m + " topic",
		// readers of their own
		"git-merge -F " + m + " topic", "git-notes add -F " + m, "git-tag -F " + m + " v1",
		"git-commit-tree -F " + m + " HEAD^{tree}",
		"orgedit --body-file " + m + " --commit-file " + r22Own,
		"orgedit --body-file " + r22Own + " --commit-file " + m,
		"ghrepo o/r edit --description-file " + m, "ghrepo o/r edit --description-file=" + m,
		// every abbreviation of --file, down to one letter
		"git notes append --f " + m, "git merge --fi " + m + " topic", "git merge --f=" + m + " topic",
		// an alias from the configuration or the environment
		"env git -c alias.z=commit z -F " + m, "A=commit git --config-env=alias.z=A z -F " + m,
		"A=commit git --config-env alias.z=A z -F " + m, "git -c ALIAS.z=commit z -F " + m,
		// quotes hide nothing
		`git commit -F "` + m + `"`, "git commit -F '" + m + "'", `ghpr o/r create --body-file "` + m + `"`,
	} {
		if f := Check(cmd, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%q is admitted; it reads a file in the scratchpad root", cmd)
		}
	}
}

// Commands that name no message file, or name one this check reads exactly.
func TestRound22EverydayCommandsAreAdmitted(t *testing.T) {
	for _, cmd := range []string{
		`timeout 60 git diff "$base" -- file.go`,
		`x=$(git show "$rev:profile.go")`,
		"cd $D && GOTOOLCHAIN=go1.27.5 go test ./cmd/ghpr -run TestFirst",
		`agentsync claim --note "git commit file guard" x`,
		`agentsync claim --note "fix git commit file" repo`,
		"$S $D/deck.md --html --allow-local-files -o $D/out.pdf",
		"D=/Users/x/d; S=/Users/x/.local/bin/slides; $S $D/deck.md --html --allow-local-files -o $D/out.pdf",
		`(cd /Users/x/repo && git commit -m "Fix typo")`,
		`timeout 60 git commit -m "Fix typo"`,
		`out=$(git commit -m "first" 2>&1)`,
		"git commit -m -F", "git commit --message --file=x",
		"git commit --no-template -F " + r22Own, "git merge --squash -F " + r22Own + " topic",
		"git merge -s ort -F " + r22Own + " topic", "git-merge -F " + r22Own + " topic",
		"orgedit --body-file " + r22Own + " --commit-file " + r22Own,
		"ghrepo o/r edit --description-file " + r22Own, "ghrepo o/r edit --description text",
		`ghpr o/r create --head b --title t --body-file "/Users/me/Library/Application Support/agentscope/body3.txt"`,
		"git commit -F '/Users/me/Library/Application Support/t/m.txt'",
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q: want it admitted, got %q", cmd, f.Why)
		}
	}
}

// Only a path wholly between one pair of quotes, plain inside, is read.
func TestRound22OtherQuotedPathsAreRefused(t *testing.T) {
	for _, p := range []string{
		`"/srv/"m.txt`, `/srv/"m.txt"`, `"/srv/""m.txt"`, `"/srv/$X"`, `"$X"`, `"/srv/a\"b"`, `"/srv/a\\b"`,
		`'/srv/a\b'`, `'/srv/$X'`, `"/srv/*"`, `'/srv/a!b'`, `$'/srv/m.txt'`, `$"/srv/m.txt"`, `""`, `''`,
		`"srv/m.txt"`, `"/srv/../m.txt"`, `"~/m.txt"`, "\"/srv/`x`\"", `"/srv/a` + "\n" + `b"`, `"/srv/a` + "\t" + `b"`,
	} {
		if f := Check("git commit -F "+p, "/srv", "/home/u"); !f.Found() {
			t.Errorf("%s is admitted as a message file", p)
		}
	}
}

// Every option of every table, read in front of the file option: a flag leaves
// the file visible, an option with a value takes the next word and no more.
func TestRound22EveryTableEntryLeavesTheFileVisible(t *testing.T) {
	for sub, o := range readerOptions {
		check := func(opt string, valued bool) {
			if valued {
				opt += " v"
			}
			f := Check("git "+sub+" "+opt+" -F "+r22Shared, "/srv", "/home/u")
			if !f.Hit() {
				t.Errorf("git %s %s -F <shared>: want the shared file found, got %q", sub, opt, f.Why)
			}
		}
		for _, c := range o.valued {
			check("-"+string(c), true)
		}
		for _, c := range o.flags + o.attached {
			check("-"+string(c), false)
		}
		for name, valued := range o.long {
			if name == "file" {
				continue
			}
			check("--"+name, valued)
			// `--no-contains` and `--no-merged` of tag are options of their own,
			// with a value: they have their own entry, checked as such.
			if _, own := o.long["no-"+name]; !own && !strings.HasPrefix(name, "no-") {
				check("--no-"+name, false)
			}
		}
	}
}

// The pre-check looks for the flags the fleet tools declare, all of them.
func TestToolFileFlagsAreThoseOfGhTools(t *testing.T) {
	seen := map[string]bool{}
	for _, flags := range ghTools {
		for _, f := range flags {
			seen[f] = true
		}
	}
	var want []string
	for f := range seen {
		want = append(want, f)
	}
	got := append([]string(nil), toolFileFlags...)
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, " ") != strings.Join(got, " ") {
		t.Errorf("toolFileFlags = %v, ghTools declares %v", got, want)
	}
}
