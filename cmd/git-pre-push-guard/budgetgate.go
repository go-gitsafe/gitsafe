package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// budgetgateName is the fleet program that judges a push (go-fleettools
// fleettools cmd/budgetgate, `budgetgate pre-push`, v0.217.0). Its contract is
// git's own pre-push one: arguments `<remote-name> <remote-url>`, one line per
// ref on stdin, exit 0 allowed, exit 1 refused or not judged. The waiver
// BUDGETGATE_SKIP="<reason>" (at least 3 non-blank characters) is read by
// budgetgate itself from its environment, so this guard only has to let the
// environment through: it never judges a waiver, which keeps one definition.
const budgetgateName = "budgetgate"

// budgetgateLookup finds the binary; a var so a test can point it elsewhere.
var budgetgateLookup = exec.LookPath

// judgeBudgetgate runs `budgetgate pre-push <remote> <url>` over the same refs.
// FAIL CLOSED, unlike the judges above: a binary that is missing, not
// executable or that cannot be started is a push that was not judged, and a
// push that was not judged is refused -- never passed.
func judgeBudgetgate(args []string, refs []byte, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		return 0 // nothing to judge: git always passes both
	}
	bin, err := budgetgateLookup(budgetgateName)
	if err != nil {
		fmt.Fprintf(stderr, "\ngit: refusing to push -- %s is not installed or not executable (%v).\n\n", budgetgateName, err)
		fmt.Fprintf(stderr, "  The push cannot be judged without it, and an unjudged push is refused:\n")
		fmt.Fprintf(stderr, "      GOBIN=~/.local/bin go install github.com/go-fleettools/fleettools/cmd/budgetgate@latest\n\n")
		return 1
	}
	cmd := exec.Command(bin, "pre-push", args[0], args[1])
	cmd.Stdin = bytesReader(refs)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = os.Environ() // BUDGETGATE_SKIP travels here, judged by budgetgate
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if asExit(err, &ee) {
			fmt.Fprintf(stderr, "\ngit: refusing to push -- budgetgate pre-push exited %d.\n\n", ee.ExitCode())
		} else {
			fmt.Fprintf(stderr, "\ngit: refusing to push -- %s could not be run: %v\n\n", bin, err)
		}
		return 1
	}
	return 0
}
