package sumdb

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/mod/module"
)

// FuzzClassify feeds the reader of `go mod download -json` (the response
// parser: its input is whatever a proxy, a database or a broken toolchain made
// the go command print) arbitrary stdout and stderr. It must not panic, and it
// must never call a module INDEXED unless the output holds a result with a Sum:
// an unreadable answer is never a pass. The seed corpus is committed under
// testdata/fuzz/FuzzClassify.
func FuzzClassify(f *testing.F) {
	for _, s := range []string{
		``,
		`{}`,
		`{"Path":"example.com/Mod","Version":"v1.0.0","Sum":"h1:a=","GoModSum":"h1:b="}`,
		`{"Error":"verifying module: reading https://sum.golang.org/lookup/x: 404 Not Found"}`,
		`{"Error":"SECURITY ERROR"}`,
		`{"Error":"requires go >= 9.9"}`,
		`{"Sum":`,
		`[1,2,3]`,
		"\x00\xff{",
		`{"Sum":"h1:a=","Error":"x"}`,
	} {
		f.Add(s, "")
		f.Add(s, "go: some stderr")
	}
	f.Fuzz(func(t *testing.T, stdout, stderr string) {
		m := module.Version{Path: "example.com/Mod", Version: "v1.0.0"}
		for _, runErr := range []error{nil, errors.New("exit status 1")} {
			ans, _, _ := classify(m, []byte(stdout), []byte(stderr), runErr)
			if ans == indexed && !strings.Contains(stdout, `"Sum"`) {
				t.Fatalf("INDEXED without a Sum: stdout %q stderr %q err %v", stdout, stderr, runErr)
			}
		}
	})
}
