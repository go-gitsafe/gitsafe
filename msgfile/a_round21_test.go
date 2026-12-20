package msgfile

import (
	"strings"
	"testing"
)

// What a reader is given and this check cannot read exactly is refused by the
// guard that says why, even when the path beside it would be admitted: without
// the guard each of these commands is admitted.
func TestUnreadReaderOptionsAreRefusedWithTheirReason(t *testing.T) {
	const file = "/srv/messages/m.txt" // absolute, literal, outside the scratchpad
	for _, c := range []struct{ name, cmd, why string }{
		{"abbreviated --file", "git notes add --fil " + file, "an abbreviation of --file is not read here"},
		{"abbreviated --file=", "git merge --fil=" + file + " topic", "an abbreviation of --file is not read here"},
		{"short option of another subcommand", "git tag -q -F " + file + " v1", "a short option of git tag that this check does not know"},
		{"unknown short option", "git commit -X -F " + file, "a short option of git commit that this check does not know"},
		{"words from an expansion", "ghissue comment 1 $OPTS", "an unquoted expansion, glob or brace list"},
		{"words from a glob", "ghrelease v1 --notes-file " + file + " *", "an unquoted expansion, glob or brace list"},
		{"abbreviated --body-file", "ghpr edit 1 --title body-file --body-fil " + file, "an abbreviation of --body-file is not read here"},
		{"abbreviated --notes-file", "ghrel edit v1 --title notes-file --notes-f=" + file, "an abbreviation of --notes-file is not read here"},
		{"fleet tool behind a wrapper", "env ghissue comment 1 --body-file " + file, "appears here behind a wrapper"},
	} {
		f := Check(c.cmd, "/srv", "/home/u")
		if !f.Found() || !strings.Contains(f.Why, c.why) {
			t.Errorf("%s: %q: want a refusal saying %q, got found=%v why=%q", c.name, c.cmd, c.why, f.Found(), f.Why)
		}
	}
	// The same commands spelled out are admitted: the refusals above are about
	// the spelling, not the file.
	for _, cmd := range []string{
		"git notes add --file " + file,
		"git tag -a -F " + file + " v1",
		"git commit -q -F " + file,
		"ghissue comment 1 --body-file " + file,
		"ghrel edit v1 --notes-file=" + file,
		"env ghissue list",
	} {
		if f := Check(cmd, "/srv", "/home/u"); f.Found() {
			t.Errorf("%q: want it admitted, got %q", cmd, f.Why)
		}
	}
}
