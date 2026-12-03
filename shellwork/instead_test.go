package shellwork

import (
	"strings"
	"testing"
)

// ⛔ The advice must not itself be refused: 1144 of 4945 pipeline refusals in a
// week were retried and refused again, because the old text named /tmp.
func TestPipelineInsteadIsACommandThatPasses(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{`ghmerge --help </dev/null 2>&1 | head -20`, "brief -n 20 --head -- ghmerge --help </dev/null 2>&1"},
		{`go test ./... | tail -5`, "brief -n 5 -- go test ./..."},
		{`go test ./... | tail`, "brief -n 10 -- go test ./..."},
		{`go test ./... | tail -n 7`, "brief -n 7 -- go test ./..."},
		{`go vet ./... | tail -n7`, "brief -n 7 -- go vet ./..."},
		{`git log | grep fix`, "> ~/Documents/VCS/GIT/localhost/out-<topic>.txt 2>&1"},
		{`a | head -5 | sort`, "Read tool"},
		{`a | tail -f`, "Read tool"},
		{`a | head -n`, "Read tool"},
		{`a | head -n x`, "Read tool"},
	} {
		f := Check(c.cmd)
		if !f.Found() || f.Kind != "a pipeline" {
			t.Fatalf("%q: not refused as a pipeline: %+v", c.cmd, f)
		}
		if !strings.Contains(f.Instead, c.want) {
			t.Errorf("%q: Instead = %q, want it to contain %q", c.cmd, f.Instead, c.want)
		}
		if strings.Contains(f.Instead, "/tmp") {
			t.Errorf("%q: advice names the volatile /tmp: %q", c.cmd, f.Instead)
		}
	}
}
