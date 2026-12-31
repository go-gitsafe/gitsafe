package main

import (
	"os"
	"testing"

	"github.com/go-gitsafe/gitsafe/darwingate"
)

// realJudge is judgeDarwin as shipped. The other tests are not about the macOS
// rule, and their fake GitHubs serve no tree: they answer "no module".
var realJudge = judgeDarwin

func TestMain(m *testing.M) {
	judgeDarwin = func(string, string, string) (darwingate.Verdict, error) { return darwingate.Verdict{}, nil }
	os.Exit(m.Run())
}
