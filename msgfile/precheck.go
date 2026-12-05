package msgfile

import "strings"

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
	if strings.ContainsAny(cmd, "\\{") {
		return true
	}
	t := cmd
	if strings.ContainsAny(t, "'\"") {
		t = strings.NewReplacer("'", "", "\"", "").Replace(t)
	}
	if (strings.Contains(t, "commit") || strings.Contains(t, "tag")) &&
		(strings.Contains(t, "F") || strings.Contains(strings.ToLower(t), "fi")) {
		return true
	}
	if strings.Contains(t, "body-file") || strings.Contains(t, "notes-file") {
		return true
	}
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
		// a shell may be bash, zsh, dash, ksh, csh, tcsh or fish: walk back over
		// the letters of such a name when w is "sh".
		start := j
		if w == "sh" {
			for start > 0 && isLetter(t[start-1]) {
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

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isNameByte(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
}
