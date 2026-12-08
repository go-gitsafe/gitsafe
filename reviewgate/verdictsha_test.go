package reviewgate

import (
	"runtime"
	"strings"
	"testing"
)

// The head SHA of go-binfmt/metallib#2, whose comment ghmerge v0.89.0 refused.
const metallibHead = "a7d7fd0bcaab54002e7afb2c1279a99bbd78fd3b"

func TestVerdictBoundToAHeadSHA(t *testing.T) {
	other := "b7d7fd0bcaab54002e7afb2c1279a99bbd78fd3b"
	for _, c := range []struct {
		name   string
		body   string
		word   string
		errHas []string // all must appear in the refusal; none = accepted
	}{
		// (a) the bound form
		{"bound to the head, no space", "Verdict:MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"bound to the head, space", "Verdict: SOUND at " + metallibHead, "SOUND", nil},
		{"bound to the head, bold", "**Verdict:** APPROVE at " + metallibHead, "APPROVE", nil},
		{"bound to another sha", "Verdict: MERGE-OK at " + other, "", []string{other, metallibHead}},
		{"bound to a prefix", "Verdict: MERGE-OK at " + metallibHead[:12], "", []string{metallibHead[:12], metallibHead}},
		{"bound to a prefix of 39", "Verdict:MERGE-OK at " + metallibHead[:39], "", []string{metallibHead[:39], metallibHead}},
		{"blocking word bound to the head", "Verdict: DEFECT at " + metallibHead, "", []string{"DEFECT"}},
		{"double space is not the form", "Verdict: MERGE-OK  at " + metallibHead, "", []string{"is not one of"}},
		// (b) several lines
		{"two equal bound lines", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict:MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"words disagree", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict: SOUND at " + metallibHead, "",
			[]string{"Verdict:MERGE-OK at " + metallibHead, "Verdict:SOUND at " + metallibHead}},
		{"shas disagree, one is not the head", "Verdict: MERGE-OK at " + metallibHead + "\nVerdict: MERGE-OK at " + other, "", []string{other, metallibHead}},
		{"bare then bound, same word", "Verdict: MERGE-OK\nVerdict: MERGE-OK at " + metallibHead, "MERGE-OK", nil},
		{"bare words disagree", "Verdict: MERGE\nVerdict: APPROVE", "", []string{"disagree", "Verdict:MERGE", "Verdict:APPROVE"}},
		// the metallib comment: the incident's two lines
		{"metallib comment", "Reviewed " + metallibHead + ".\n\nVerdict:MERGE-OK at " + metallibHead + "\n\nVerdict: MERGE-OK", "MERGE-OK", nil},
		// (c) bare verdicts as before
		{"bare", "Verdict: MERGE-OK", "MERGE-OK", nil},
		{"bare no space", "Verdict:SOUND", "SOUND", nil},
		{"bare padded", "  Verdict:   SOUND \t", "SOUND", nil},
		{"bare unknown word", "Verdict: MERGE after fixes", "", []string{"is not one of"}},
		{"none", "no verdict here", "", []string{"holds no line"}},
		// bounds
		{"a long line under the cap is quoted clipped", "Verdict: " + strings.Repeat("B", 900), "", []string{"is not one of", "..."}},
		{"a very long unknown word is clipped", "Verdict: MERGE-OK\nVerdict: " + strings.Repeat("A", 5000), "", []string{"is not one of", "..."}},
		{"a very long bound sha is clipped", "Verdict: MERGE-OK at " + strings.Repeat("a", 3000), "", []string{"is bound to", "..."}},
		{"an upper-case bound sha is the head", "Verdict: MERGE-OK at " + strings.ToUpper(metallibHead), "MERGE-OK", nil},
		{"an upper-case bound sha that is not the head", "Verdict: MERGE-OK at " + strings.ToUpper(other), "", []string{strings.ToLower(other), metallibHead}},
		{"a body over the bound", "Verdict: MERGE-OK\n" + strings.Repeat("x\n", maxVerdictBody) + "Verdict: DEFECT", "", []string{tooBig}},
		{"many short lines under the bound are all read", "Verdict: MERGE-OK\n" + strings.Repeat("x\n", 50000) + "Verdict: DEFECT", "", []string{"DEFECT"}},
		{"exactly 4096 lines and a newline is read", "Verdict: MERGE-OK\n" + strings.Repeat("x\n", 4094), "MERGE-OK", nil},
		{"long prose that mentions a verdict is not a verdict", strings.Repeat("the verdict is pending ", 80) + "\nVerdict: MERGE-OK", "MERGE-OK", nil},
		{"a long fenced line that mentions a verdict is quoted", "```\n" + strings.Repeat("verdict ", 300) + "\n```\nVerdict: MERGE-OK", "MERGE-OK", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			word, err := verdict(c.body, metallibHead)
			if len(c.errHas) == 0 {
				if err != nil || word != c.word {
					t.Fatalf("word %q err %v, want %q", word, err, c.word)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted %q, want refusal naming %v", word, c.errHas)
			}
			if len(err.Error()) > 400 {
				t.Errorf("refusal of %d bytes quotes untrusted text unbounded", len(err.Error()))
			}
			for _, s := range c.errHas {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("refusal %q lacks %q", err, s)
				}
			}
		})
	}
}

// The whole path: the metallib comment through Check, on a head the fake serves.
func TestCheckAcceptsTheMetallibShapedComment(t *testing.T) {
	body := "Reviewed " + head + "\nVerdict:MERGE-OK at " + head + "\nVerdict: MERGE-OK"
	f := newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body)})
	if res, err := run(t, f, rv); err != nil || res.Word != "MERGE-OK" {
		t.Fatalf("res %+v err %v", res, err)
	}
	stale := strings.Repeat("c", 40)
	f = newFake(map[string]map[string]any{"pulls/7/reviews/11": review("bob", body+"\nVerdict: MERGE-OK at "+stale)})
	if _, err := run(t, f, rv); err == nil || !strings.Contains(err.Error(), stale) || !strings.Contains(err.Error(), head) {
		t.Fatalf("err = %v", err)
	}
}

// padded shapes that once hid a blocking line from the parser (a line over 1024
// bytes was skipped before trimming, fence tracking and marker stripping).
func hiddenShapes(block string) map[string]string {
	pad := strings.Repeat("- ", 520)
	return map[string]string{
		"list padding":          "Verdict: MERGE-OK\n" + pad + block + "\n",
		"padding before":        "Verdict: MERGE-OK\n" + pad + "\n" + block + "\n",
		"long closing fence":    "Verdict: MERGE-OK\n```\nx\n" + strings.Repeat("`", 1100) + "\n" + block + "\n",
		"long opening fence":    "Verdict: MERGE-OK\n```" + strings.Repeat("a", 1100) + "\nVerdict: SOUND\n```\n" + block + "\n",
		"emphasis in the word":  "Verdict: MERGE-OK\n" + strings.Repeat(" ", 1100) + "\n" + "V*e*rdict: " + strings.TrimPrefix(block, "Verdict: ") + "\n",
		"emphasis then padding": "Verdict: MERGE-OK\n**" + strings.Repeat("*", 1100) + "Verdict:** " + strings.TrimPrefix(block, "Verdict: ") + "\n",
		"word past byte 1024":   "Verdict: MERGE-OK\n" + strings.Repeat("*", 1100) + "Verdict: " + strings.TrimPrefix(block, "Verdict: ") + "\n",
	}
}

func TestAPaddedBlockingLineIsNeverHidden(t *testing.T) {
	for _, word := range []string{"DEFECT", "BLOCK", "CHANGES"} {
		for name, body := range hiddenShapes("Verdict: " + word) {
			t.Run(word+"/"+name, func(t *testing.T) {
				if got, err := verdict(body, metallibHead); err == nil {
					t.Fatalf("accepted %q though the body holds Verdict: %s", got, word)
				}
				if word == "BLOCK" && onlyDefect(body) {
					t.Fatal("a body holding a BLOCK is superseded as only a DEFECT")
				}
			})
		}
	}
}

// A body of blank lines costs memory per line, so the parser's per-line work must
// not allocate: building a strings.Replacer for each line took 6.7 GB on 1 MiB.
func TestParsingBlankLinesDoesNotAllocatePerLine(t *testing.T) {
	body := strings.Repeat("\n", maxVerdictBody)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, _ = verdict(body, metallibHead)
	runtime.ReadMemStats(&after)
	const bound = 128 << 20 // strings.Split's slice of 1M headers is 16 MiB
	if got := after.TotalAlloc - before.TotalAlloc; got > bound {
		t.Fatalf("parsing a %d-byte body of blank lines allocated %d bytes, bound %d", len(body), got, bound)
	}
}

func FuzzVerdict(f *testing.F) {
	pad := strings.Repeat("- ", 520)
	for _, s := range []string{
		"Verdict: MERGE-OK", "Verdict:SOUND at " + metallibHead, "Verdict: MERGE at abc", "Verdict: A\nVerdict: B",
		"```\nVerdict: DEFECT\n```", "<!-- Verdict: SOUND", "Verdict: " + strings.Repeat("A", 3000), "\x00\xff Verdict:",
		pad, strings.Repeat("*", 1100), strings.Repeat(" ", 1100), "Verdict: MERGE-OK at " + strings.ToUpper(metallibHead),
	} {
		f.Add(s, uint8(0))
		f.Add(s, uint8(200))
	}
	f.Fuzz(func(t *testing.T, s string, at uint8) {
		word, err := verdict(s, metallibHead)
		if err == nil && !approving[word] {
			t.Fatalf("accepted %q for %q", word, s)
		}
		_ = onlyDefect(s)

		// Differential: insert a blocking line, at the start of a line, into a body
		// made only of filler that cannot open a fence, a comment or code, and the
		// gate must not approve it. s is stripped of those openers first.
		filler := strings.NewReplacer("`", "", "~", "", "<", "", "\t", "", "\r", "").Replace(s)
		lines := strings.Split(filler, "\n")
		i := int(at) % (len(lines) + 1)
		// Each blocker is also inserted behind padding over 1024 bytes, behind a
		// fence closed by a 1100-character delimiter, and (plain ones) with its
		// word past byte 1024 behind emphasis markers: the shapes a per-line
		// length skip once hid.
		long := strings.Repeat("- ", 520)
		closed := []string{"```", "x", strings.Repeat("`", 1100)}
		for _, blocker := range []string{"Verdict: DEFECT", "Verdict: BLOCK", "**Verdict:** CHANGES", "- Verdict: DEFECT at " + metallibHead} {
			variants := [][]string{{blocker}, {long, blocker}, append(append([]string{}, closed...), blocker)}
			if strings.HasPrefix(blocker, "Verdict:") {
				variants = append(variants, []string{strings.Repeat("*", 1100) + blocker})
			}
			for _, v := range variants {
				ins := append(append(append([]string{"Verdict: MERGE-OK"}, lines[:i]...), v...), lines[i:]...)
				body := strings.Join(ins, "\n")
				if w, err := verdict(body, metallibHead); err == nil {
					t.Fatalf("approved %q though %q was inserted: %q", w, blocker, body)
				}
			}
		}
	})
}
