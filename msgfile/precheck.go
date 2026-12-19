package msgfile

import "strings"

// openers is how many ( [ { cmd holds, quotes not read and no closer subtracted:
// the count of a text is at least its depth in any reading, so a closer that is
// quoted, escaped or in a comment cannot lower it. One linear pass, no allocation.
func openers(cmd string) int {
	n := 0
	for i := 0; i < len(cmd); i++ {
		switch cmd[i] {
		case '(', '[', '{':
			n++
		}
	}
	return n
}

// mayInvolve is the cheap test that keeps the parser out of most Bash calls:
// building and running it costs allocations the hook would pay on every
// command. It answers false only when the text cannot name a message file for
// git commit/tag or a fleet tool, and cannot hide a shell, eval or trap whose
// text the walk would re-read or refuse. When it cannot decide, it says true
// and the command is parsed.
//
// Quote characters are removed before looking (`--f"i"le` is --file); a
// backslash or a brace expansion can build a word from pieces, so either one
// sends the command to the parser.
func mayInvolve(cmd string) bool {
	// a `$` may expand to nothing and so join the pieces of `com$x mit`: the
	// parser decides (a round-8 fuzz found 3,676 such cases the scan dismissed).
	if strings.ContainsAny(cmd, "\\{`$") {
		return true
	}
	// a name outside ASCII may fold to a shell on a volume that ignores case
	// (the long s of "ſh" is an s there); this test does not fold, the parser does.
	for i := 0; i < len(cmd); i++ {
		if cmd[i] >= 0x80 {
			return true
		}
	}
	t := cmd
	if strings.ContainsAny(t, "'\"") {
		t = strings.NewReplacer("'", "", "\"", "").Replace(t)
	}
	// `--f` is the shortest abbreviation of --file.
	if strings.Contains(t, "F") || strings.Contains(strings.ToLower(t), "fi") || strings.Contains(t, "--f") {
		// every subcommand the allowlist reads (readerSubs) and git-commit/git-tag.
		for _, s := range readerSubWords {
			if strings.Contains(t, s) {
				return true
			}
		}
		// `git --config-env=alias.c=V c -F M`: an alias names no subcommand.
		if definesAlias(t) {
			return true
		}
		// `git commi? -F M`: a glob may be the subcommand.
		if strings.ContainsAny(t, "*?[") && strings.Contains(strings.ToLower(t), "git") {
			return true
		}
	}
	for _, f := range toolFileFlags {
		if strings.Contains(t, f) {
			return true
		}
	}
	// the default macOS volume ignores case, so BASH runs bash.
	t = strings.ToLower(t)
	for _, w := range []string{"sh", "eval", "trap"} {
		if hasWord(t, w) {
			return true
		}
	}
	// a shell is named bash, zsh, dash, ksh, csh, tcsh, fish: all end in "sh".
	return false
}

// hasWord reports whether w is in t as a command word: not the tail or head of a
// longer name (`push`, `mash`, `script.sh`, `sh-lint`).
func hasWord(t, w string) bool {
	for i := 0; ; {
		j := strings.Index(t[i:], w)
		if j < 0 {
			return false
		}
		j += i
		end := j + len(w)
		// a shell may be bash, zsh, dash, ksh, csh, tcsh, fish, rbash or pdksh. The
		// longest name is five letters, so the walk back stops after three letters
		// before "sh": a fourth letter makes the byte before the name a name byte and the
		// test below fails. An unbounded walk was quadratic on a long run of
		// letters.
		start := j
		if w == "sh" {
			for n := 0; n < 3 && start > 0 && isLetter(t[start-1]); n++ {
				onBack()
				start--
			}
		}
		if (start == 0 || !isNameByte(t[start-1])) && (end == len(t) || !isNameByte(t[end])) {
			if w != "sh" || isShell(t[start:end]) {
				return true
			}
		}
		i = j + 1
	}
}

// onBack is called at each step back over a letter; a test counts them to show
// the cost stays linear whatever the machine's load.
var onBack = func() {}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isNameByte(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
}
