package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The pre-push guards (git-pre-push-guard, which runs budgetgate pre-push) live
// in one hooks directory. They protect nothing if the push is told to skip
// hooks or if git is looking at another directory, so gitpush refuses both.

// noVerify reports whether the push arguments skip the pre-push hook.
func noVerify(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false // what follows is a remote or a refspec
		}
		// git's parse-options accepts any unambiguous prefix of a long option;
		// "--no-ver" is ambiguous with --no-verbose, "--no-veri" is not.
		if len(a) >= len("--no-veri") && strings.HasPrefix("--no-verify", a) {
			return true
		}
	}
	return false
}

// userHomeDir is a var so a test can make the home directory unknown.
var userHomeDir = os.UserHomeDir

// guardedHooksDir is the directory git must read hooks from.
var guardedHooksDir = func() string {
	home, err := userHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "git", "hooks")
}

// hooksPathReader answers `git config --get [--global|--local] core.hooksPath`
// for a scope ("" is the effective value); ok is false when it is unset.
var hooksPathReader = func(scope string) (string, bool) {
	args := []string{"config", "--get"}
	if scope != "" {
		args = append(args, "--"+scope)
	}
	v, err := gitOutput(append(args, "core.hooksPath")...)
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}

// samePath compares a configured value, with ~ expanded, to the guarded dir.
func samePath(value, guarded string) bool {
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := userHomeDir()
		if err != nil {
			return false
		}
		value = filepath.Join(home, strings.TrimPrefix(value, "~"))
	}
	return filepath.Clean(value) == filepath.Clean(guarded)
}

// hooksPathProblem returns "" when git reads the guarded hooks directory in
// every scope, otherwise the reason it does not. An unset effective value is a
// problem too: git then reads .git/hooks and the guard never runs.
func hooksPathProblem(guarded string) string {
	if guarded == "" {
		return "the home directory is unknown, so the guarded hooks directory cannot be named"
	}
	for _, scope := range []string{"global", "local"} {
		if v, ok := hooksPathReader(scope); ok && !samePath(v, guarded) {
			return fmt.Sprintf("core.hooksPath (%s) is %q, not %s", scope, v, guarded)
		}
	}
	v, ok := hooksPathReader("")
	if !ok {
		return "core.hooksPath is not set, so git runs no global pre-push guard (expected " + guarded + ")"
	}
	if !samePath(v, guarded) {
		return fmt.Sprintf("core.hooksPath is %q, not %s", v, guarded)
	}
	return ""
}
