package sumdb

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Waiver validates the reason of an opt-out (ghrelease --no-sumdb) and returns
// it on one line. There is no default: an empty reason is refused, and so is
// one holding a control or an invisible format character (a zero-width space,
// a bidi override), which would read as empty or as something else.
func Waiver(flag, reason string) (string, error) {
	one := strings.Join(strings.Fields(reason), " ")
	if one == "" {
		return "", fmt.Errorf("%s needs a reason; there is no default and an empty one is refused", flag)
	}
	for _, r := range one {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", fmt.Errorf("%s: the reason holds the invisible character %U; write it in plain text", flag, r)
		}
	}
	return one, nil
}

// Stamp is the public record of a waived wait, for release notes or a comment.
// The reason is typed by a person and lands in public text, so it goes in a code
// span whose fence is longer than any run of backticks inside it: an @mention,
// an issue reference or an HTML comment in it stays inert.
func Stamp(verb, flag, reason string) (string, error) {
	if reason == "" {
		return "", errors.New("Stamp: no reason")
	}
	longest, run := 0, 0
	for _, r := range reason {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	return fmt.Sprintf("%s WITHOUT waiting for the checksum database (%s): %s %s %s", verb, flag, fence, reason, fence), nil
}
