package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Refusal is one Bash call a PreToolUse hook refused, with what it cost: how
// many Bash calls the session spent before one was not refused.
//
// ⭐ THIS IS THE MEASURE guardscan LACKED. The rules answer "what WOULD be
// refused"; the transcripts also hold what WAS, as a tool_result whose text
// begins "PreToolUse:Bash hook error", keyed by tool_use_id to the call that
// provoked it. The cost of a refusal is the turns that follow it, so the chain
// is read from the order of the calls, not guessed from the count.
type Refusal struct {
	File    string
	Time    time.Time
	Command string
	Head    string // the message's first line, minus anything quoted from the command
	Turns   int    // consecutive refused Bash calls from this one: 1 = the next call passed
}

type bashCall struct {
	id      string
	command string
	ts      time.Time
	refused bool
	head    string
}

// Refusals walks dir for transcripts touched since cutoff and returns every
// refused Bash call at or after it.
//
// ⛔ A REFUSAL IS READ FROM THE RESULT, NOT INFERRED FROM THE COMMAND. The
// current rules are not the rules of last Tuesday; a command that would be
// refused today and was not then is not a refusal that cost anything.
func Refusals(dir string, cutoff time.Time, maxLine int) (refs []Refusal, files int, err error) {
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if path == dir && err != nil {
			return err // a root that cannot be read is not an empty machine
		}
		// An unreadable subtree reaches here as its directory entry, so IsDir
		// skips it and the rest is still measured; d is nil only for the root,
		// which returned above.
		if d == nil || d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if info, e := d.Info(); e != nil || info.ModTime().Before(cutoff) {
			return nil
		}
		files++
		more, e := refusalsIn(path, cutoff, maxLine)
		if e != nil {
			return e
		}
		refs = append(refs, more...)
		return nil
	})
	return refs, files, err
}

type tBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
	Input     struct {
		Command string `json:"command"`
	} `json:"input"`
}

type tLine struct {
	Timestamp string `json:"timestamp"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func refusalsIn(path string, cutoff time.Time, maxLine int) ([]Refusal, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var calls []*bashCall
	byID := map[string]*bashCall{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, min(1<<20, maxLine)), maxLine)
	for sc.Scan() {
		b := sc.Bytes()
		// Only two kinds of line matter; skipping the rest is what keeps a
		// week of multi-gigabyte transcripts readable in seconds.
		isUse := strings.Contains(string(b), `"name":"Bash"`)
		isRes := strings.Contains(string(b), `hook error`)
		if !isUse && !isRes {
			continue
		}
		var l tLine
		if json.Unmarshal(b, &l) != nil {
			continue
		}
		var blocks []tBlock
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, l.Timestamp)
		for _, bl := range blocks {
			switch bl.Type {
			case "tool_use":
				if bl.Name == "Bash" {
					c := &bashCall{id: bl.ID, command: bl.Input.Command, ts: ts}
					calls = append(calls, c)
					byID[bl.ID] = c
				}
			case "tool_result":
				c := byID[bl.ToolUseID]
				if c == nil || !bl.IsError {
					continue
				}
				if text := resultText(bl.Content); strings.HasPrefix(text, "PreToolUse:Bash hook error") {
					c.refused = true
					c.head = refusalHead(text)
				}
			}
		}
	}

	// ⛔ A line over maxLine stops the scan; read as the end of the file it would
	// drop the refusals after it and cut every retry chain short.
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	var out []Refusal
	for i, c := range calls {
		if !c.refused || c.ts.Before(cutoff) {
			continue
		}
		turns := 1
		for j := i + 1; j < len(calls) && calls[j].refused; j++ {
			turns++
		}
		out = append(out, Refusal{File: path, Time: c.ts, Command: c.command, Head: c.head, Turns: turns})
	}
	return out, nil
}

func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var sb strings.Builder
		for _, p := range parts {
			sb.WriteString(p.Text)
		}
		return sb.String()
	}
	return ""
}

// refusalHead is the message's first sentence with quoted text taken out: the
// same rule says the same thing about every command, so the head groups them.
func refusalHead(text string) string {
	text = strings.TrimPrefix(text, "PreToolUse:Bash hook error:")
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "Refused:"))
	if i := strings.IndexAny(text, "\n`"); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSpace(text)
	if len(text) > 90 {
		text = text[:90]
	}
	return text
}

// refusalRow is one group of the report: a message head and what it cost.
type refusalRow struct {
	Head      string
	N         int
	Turns     int
	OneTurn   int // refusals whose very next Bash call was not refused
	Examples  map[string]int
	CurrentBy map[string]int // rules that still match the command today
}

func groupRefusals(refs []Refusal, now func(string) []string) []*refusalRow {
	by := map[string]*refusalRow{}
	for _, r := range refs {
		row := by[r.Head]
		if row == nil {
			row = &refusalRow{Head: r.Head, Examples: map[string]int{}, CurrentBy: map[string]int{}}
			by[r.Head] = row
		}
		row.N++
		row.Turns += r.Turns
		if r.Turns <= 1 {
			row.OneTurn++
		}
		row.Examples[r.Command]++
		if now != nil {
			for _, name := range now(r.Command) {
				row.CurrentBy[name]++
			}
		}
	}
	rows := make([]*refusalRow, 0, len(by))
	for _, r := range by {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].N != rows[j].N {
			return rows[i].N > rows[j].N
		}
		return rows[i].Head < rows[j].Head
	})
	return rows
}
