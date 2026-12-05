package msgfile

import "testing"

// ⛔ A shell that reads its script from stdin, a pipe or a file the guard cannot
// see runs text nobody checked: it is refused. `sh script.sh` and `-c` are read.
func TestShellReadingUnseenScriptIsRefused(t *testing.T) {
	root, _, _, durable, home := world(t)
	f := root + "/m.txt"
	run(t, durable, home, map[string]string{
		"piped":           "echo x | bash",
		"bare shell":      "bash",
		"bare sh":         "sh",
		"dash s":          "sh -s",
		"dash s combined": "bash -xs",
		"dash s arg":      "sh -s arg",
		"lone dash":       "zsh -",
		"redirect":        "bash < script.txt",
		"option value":    "bash -o pipefail",
		"plus option":     "dash +o posix",
		"rcfile":          "bash --rcfile rc",
		"double dash":     "bash --",
		"wrapped":         "env bash",
		"in a subshell":   "(ksh)",
	}, true)
	run(t, durable, home, map[string]string{
		"script file":      "sh script.sh",
		"script with args": "bash script.sh -s",
		"script via dash":  "bash -- script.sh",
		"c string":         "bash -c 'echo hi'",
		"version":          "bash --version",
		"help":             "sh --help",
		"heredoc fed":      "bash <<EOF\necho hi\nEOF",
		"here-string fed":  "sh <<< 'echo hi'",
		"option, script":   "bash -o pipefail script.sh",
		"not a shell":      "echo source",
		"source":           "source f",
		"dot":              ". f",
		"source in list":   "echo a; source f",
		"venv":             ". .venv/bin/activate && pytest",
		"dotted name":      "echo .",
	}, false)
	// The nested rules still apply to a script that is visible.
	run(t, durable, home, map[string]string{
		"c string":    "bash -c 'git commit -F " + f + "'",
		"heredoc":     "sh <<EOF\ngit commit -F " + f + "\nEOF",
		"here-string": "sh <<< 'git commit -F " + f + "'",
	}, true)
}

// A wrapper that unwraps to nothing leaves no words: allowed, and no panic.
func TestEmptyWordsAfterUnwrapAreAllowed(t *testing.T) {
	_, _, _, durable, home := world(t)
	for _, c := range []string{"env", "nohup", "command", "env -i", "time", "exec", "env -i env", "nohup nohup"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q: Check must allow a wrapper alone, but it crashed with %v", c, r)
				}
			}()
			if got := Check(c, durable, home); got.Found() {
				t.Errorf("%q refused: %+v", c, got)
			}
		}()
	}
}
