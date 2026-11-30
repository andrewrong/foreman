package decide

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	hexRunRE   = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
	digitsRE   = regexp.MustCompile(`[0-9]+`)
	reasonHint = regexp.MustCompile(`(?i)fail|error|panic|expected|missing|must|cannot|undefined|denied|invalid`)
)

const maxSignature = 200

// FailureReason is the first failure reason of a log tail: the first line that
// reads like a failure, else the first non-blank line. Digits and commit
// hashes are stripped so that the same failure on another commit or at
// another time reads the same.
func FailureReason(logTail string) string {
	first := ""
	for _, l := range strings.Split(logTail, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if first == "" {
			first = l
		}
		if reasonHint.MatchString(l) {
			first = l
			break
		}
	}
	first = hexRunRE.ReplaceAllString(first, "")
	first = digitsRE.ReplaceAllString(first, "")
	first = strings.Join(strings.Fields(first), " ")
	return TruncRunes(first, maxSignature)
}

// FailureSignature is the failing check name plus the first failure reason
// (D-138 1). Two failures of one requirement with the same signature are the
// same failure.
func FailureSignature(failingTests []string, logTail string) string {
	name := "check"
	if len(failingTests) > 0 && failingTests[0] != "" {
		name = failingTests[0]
	}
	return name + ": " + FailureReason(logTail)
}

// TruncRunes cuts s to at most n runes.
func TruncRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
