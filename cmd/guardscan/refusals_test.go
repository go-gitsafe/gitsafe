package main

import (
	"fmt"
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
