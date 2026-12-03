package ghbyhand

import "strings"

// ghgetLine is the `ghget` spelling of a refused `gh api` read, ready to copy.
//
// ⛔ MEASURED: the template "ghget <path> [--paginate] [--field a.b.c]" left the
// operator to decide which brackets to keep. The command already says: keep
// --paginate when it was there, and a plain `--jq .a.b` is `--field a.b`.
// A jq program that is not a plain path has no ghget equivalent, so the line
// says which filter to apply afterwards instead of inventing one.
func ghgetLine(path string, words []string) string {
	out := "ghget " + path
	jq := ""
	for i, w := range words {
		switch {
		case w == "--paginate":
			out += " --paginate"
		case (w == "--jq" || w == "-q") && i+1 < len(words):
			jq = strings.Trim(words[i+1], `'"`)
		case strings.HasPrefix(w, "--jq="):
			jq = strings.Trim(strings.TrimPrefix(w, "--jq="), `'"`)
		}
	}
	if jq == "" {
		return out + " [--field a.b.c]"
	}
	if f, ok := plainJQPath(jq); ok {
		return out + " --field " + f
	}
	return out + " (then filter the JSON with a Go program: ghget has no jq)"
}

// plainJQPath turns `.a.b` into `a.b`; anything with an operator is not plain.
func plainJQPath(jq string) (string, bool) {
	if len(jq) < 2 || jq[0] != '.' {
		return "", false
	}
	for _, r := range jq[1:] {
		if !(r == '.' || r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return "", false
		}
	}
	return jq[1:], true
}
