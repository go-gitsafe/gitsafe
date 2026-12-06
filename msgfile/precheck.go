package msgfile

import "strings"

// nestingDepth is the deepest running count of openers ( [ { not yet closed by ) ] }
// in cmd, quotes not read: a quoted opener counts, which only refuses more. One
// linear pass with no allocation; the count never goes below zero.
func nestingDepth(cmd string) int {
	depth, deepest := 0, 0
	for i := 0; i < len(cmd); i++ {
		switch cmd[i] {
		case '(', '[', '{':
			depth++
			deepest = max(deepest, depth)
		case ')', ']', '}':
			depth = max(depth-1, 0)
		}
	}
	return deepest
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
	if (strings.Contains(t, "commit") || strings.Contains(t, "tag")) &&
		(strings.Contains(t, "F") || strings.Contains(strings.ToLower(t), "fi")) {
		return true
	}
	if strings.Contains(t, "body-file") || strings.Contains(t, "notes-file") {
		return true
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
