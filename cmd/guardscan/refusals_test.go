package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useLine(id, cmd, ts string) string {
	return fmt.Sprintf(`{"timestamp":%q,"message":{"content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`, ts, id, cmd)
}

func resLine(id, text string, isErr bool) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-03T10:00:00Z","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":%t,"content":%q}]}}`, id, isErr, text)
}

func TestRefusalsReadsTheResultAndTheRetryChain(t *testing.T) {
	dir := t.TempDir()
	const ref = "PreToolUse:Bash hook error: Refused: it does the work in the shell: a pipeline.\n\nit matched `a | b`"
	lines := []string{
		useLine("1", "a | b", "2026-12-03T10:00:00Z"), resLine("1", ref, true),
		useLine("2", "a | c", "2026-12-03T10:00:01Z"), resLine("2", ref, true),
		useLine("3", "a > f", "2026-12-03T10:00:02Z"), resLine("3", "ok", false),
		useLine("4", "ls", "2026-12-03T10:00:03Z"), resLine("4", "some other error", true),
	}
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refs, files, err := Refusals(dir, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 1<<20)
	if err != nil || files != 1 {
		t.Fatalf("files=%d err=%v", files, err)
	}
	if len(refs) != 2 {
		t.Fatalf("got %d refusals, want 2 (an unrelated error is not one): %+v", len(refs), refs)
	}
	if refs[0].Turns != 2 || refs[1].Turns != 1 {
		t.Errorf("turns = %d, %d; want 2, 1", refs[0].Turns, refs[1].Turns)
	}
	if want := "it does the work in the shell: a pipeline."; refs[0].Head != want {
		t.Errorf("head = %q, want %q", refs[0].Head, want)
	}
	rows := groupRefusals(refs, nil)
	if len(rows) != 1 || rows[0].N != 2 || rows[0].OneTurn != 1 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestRefusalsSkipsOldFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "old.jsonl")
	if err := os.WriteFile(p, []byte(useLine("1", "a | b", "2020-01-01T00:00:00Z")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-1000 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	_, files, _ := Refusals(dir, time.Now().Add(-time.Hour), 1<<20)
	if files != 0 {
		t.Errorf("read %d files, want 0", files)
	}
}

func TestRefusalsReadsArrayContentAndOrdersByCount(t *testing.T) {
	dir := t.TempDir()
	arr := `{"timestamp":"2026-12-03T10:00:00Z","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":true,"content":[{"type":"text","text":"PreToolUse:Bash hook error: Refused: %s."}]}]}}`
	lines := []string{
		useLine("1", "a", "2026-12-03T10:00:00Z"), fmt.Sprintf(arr, "1", "arare"),
		useLine("2", "b", "2026-12-03T10:00:01Z"), fmt.Sprintf(arr, "2", "zcommon"),
		useLine("3", "c", "2026-12-03T10:00:02Z"), fmt.Sprintf(arr, "3", "zcommon"),
	}
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refs, _, err := Refusals(dir, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 1<<20)
	if err != nil || len(refs) != 3 {
		t.Fatalf("refs=%d err=%v", len(refs), err)
	}
	rows := groupRefusals(refs, nil)
	if len(rows) != 2 || rows[0].Head != "zcommon." || rows[0].N != 2 || rows[1].Head != "arare." {
		t.Errorf("rows = %+v %+v", rows[0], rows[1])
	}
	// equal counts order by head
	tie := groupRefusals([]Refusal{{Head: "b", Turns: 1}, {Head: "a", Turns: 1}}, nil)
	if tie[0].Head != "a" {
		t.Errorf("tie order = %q first", tie[0].Head)
	}
}

func TestRefusalsErrorsOnAnUnreadableRootOrFile(t *testing.T) {
	if _, _, err := Refusals(filepath.Join(t.TempDir(), "missing"), time.Time{}, 1<<20); err == nil {
		t.Error("a missing root read as an empty machine")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(p, []byte("x\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(p); err == nil {
		f.Close()
		t.Skip("file readable despite mode 000 (running as root)")
	}
	// The OPEN error itself, not a later read error on a nil file.
	_, _, err := Refusals(dir, time.Time{}, 1<<20)
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("an unreadable transcript: err = %v, want a permission error", err)
	}
}

func TestRefusalsErrorsOnALineOverTheLimit(t *testing.T) {
	dir := t.TempDir()
	long := `{"x":"` + strings.Repeat("a", 5000) + `"}`
	body := useLine("1", "a", "2026-12-03T10:00:00Z") + "\n" + long + "\n"
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Refusals(dir, time.Time{}, 4096); err == nil {
		t.Error("a line over the limit ended the scan silently")
	}
}

func TestRefusalsCommandSaysNothingWasMeasured(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"refusals", "--transcripts", t.TempDir()}, &out, &errb); code != 1 ||
		!strings.Contains(errb.String(), "nothing was measured") {
		t.Errorf("empty dir: exit %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	if code := run([]string{"refusals", "--transcripts", filepath.Join(t.TempDir(), "missing")}, &out, &errb); code != 1 ||
		!strings.Contains(errb.String(), "guardscan:") || strings.Contains(errb.String(), "nothing was measured") {
		t.Errorf("missing dir: exit %d, stderr %q", code, errb.String())
	}
}
