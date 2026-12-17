package waiveflag

import (
	"path/filepath"
	"strings"

	"github.com/go-gitsafe/gitsafe/waiveenv"
)

// mentionsGated reports whether the line names a gated program anywhere, quoted
// or not: a line fed to a shell through a pipe can spell the program in text this
// parse never reads as a command.
//
// The raw text is searched (it holds the heredoc bodies the parse drops) and so
// are the decoded words (`'ghm”erge'` is one word to the shell).
func mentionsGated(cmd string, cmds [][]waiveenv.Word) bool {
	for p := range gated {
		if strings.Contains(cmd, p) {
			return true
		}
		for _, ws := range cmds {
			for _, w := range ws {
				if strings.Contains(w.Text, p) {
					return true
				}
			}
		}
	}
	return false
}

// streamShell finds a command that runs a shell, or sources a file, whose
// script comes from a stream (a pipe, a here-string, a process substitution,
// /dev/stdin) rather than from a word of this line, and returns its text. Such a
// line carries its program in data this parse never reads as a command.
func streamShell(cmds [][]waiveenv.Word) (string, bool) {
	for _, ws := range cmds {
		prevOpt := false
		for i := 0; i < len(ws); i++ {
			w := ws[i].Text
			if name, _, ok := strings.Cut(w, "="); ok && isIdent(name) {
				continue
			}
			base := filepath.Base(w)
			if prevOpt && !shells[base] && !wrappers[base] && base != "source" && base != "." {
				prevOpt = false // the value of a wrapper's option
				continue
			}
			prevOpt = false
			switch {
			case strings.HasPrefix(w, "-") && len(w) > 1:
				prevOpt = true
				continue
			case shells[base] || base == "source" || base == ".":
				if readsStream(ws[i+1:], shells[base]) {
					return strings.Join(texts(ws), " "), true
				}
			case wrappers[base], isNumber(w):
				continue
			}
			break
		}
	}
	return "", false
}

func texts(ws []waiveenv.Word) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Text
	}
	return out
}

// readsStream reports whether the words after a shell's (or source's) name leave
// its script to come from standard input or a device.
func readsStream(rest []waiveenv.Word, isShell bool) bool {
	for i := 0; i < len(rest); i++ {
		w := rest[i].Text
		switch {
		case strings.HasPrefix(w, "<") || strings.HasPrefix(w, ">"):
			// A redirection: a bare operator takes the next word as its operand.
			if strings.Trim(w, "<>&0123456789") == "" {
				i++
			}
		case w == "-" || strings.HasPrefix(w, "/dev/"):
			return true
		case isShell && (w == "-o" || w == "+o" || w == "-O" || w == "+O" || w == "--rcfile" || w == "--init-file"):
			i++ // an option that takes the next word as its value, not a script file
		case strings.HasPrefix(w, "--"):
		case strings.HasPrefix(w, "-") && isShell:
			if strings.Contains(w, "c") {
				return false // a command word, read by Check as a line of its own
			}
			if strings.Contains(w, "s") {
				return true
			}
		default:
			return false // a script file
		}
	}
	return true
}
