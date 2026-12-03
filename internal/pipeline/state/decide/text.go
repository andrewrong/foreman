package decide

import (
	"strings"
	"unicode/utf8"
)

const (
	maxLogLines = 80
	maxLogBytes = 8000
)

// TailLines keeps the last maxLogLines lines and at most maxLogBytes bytes.
func TailLines(s string) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
	}
	s = strings.Join(lines, "\n")
	if len(s) > maxLogBytes {
		s = s[len(s)-maxLogBytes:]
		for !utf8.ValidString(s) { // do not start in the middle of a rune
			s = s[1:]
		}
	}
	return s
}
