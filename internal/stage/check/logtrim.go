package check

import (
	"strings"
	"unicode/utf8"
)

// D-102 ③: a failing L0 log keeps its head as well as its tail. go test prints
// "panic: test timed out" and the "running tests:" lines near the start of its
// output and then thousands of goroutine lines, so a tail alone loses the one
// line that names the hanging test. head + marker + tail stays within
// MaxLogLines lines and MaxLogBytes bytes, the limits the findings table and
// PF-CTX apply again downstream.
const (
	logHeadLines = 12
	logHeadBytes = 2000
	logTailLines = MaxLogLines - logHeadLines - 2 // the marker takes one line, one more is slack
	logTailBytes = 5800
	logMarker    = "[... middle of the log omitted ...]"
)

// logTail returns out unchanged when it fits, else its first lines, a marker
// line and its last lines.
func logTail(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if s := strings.Join(lines, "\n"); len(lines) <= MaxLogLines && len(s) <= MaxLogBytes {
		return s
	}
	whole := strings.Join(lines, "\n")
	if len(lines) <= logHeadLines+logTailLines {
		// Few but long lines: cut by bytes (the two cuts cannot overlap, the log is longer than both).
		return cutHead(whole, logHeadBytes) + "\n" + logMarker + "\n" + cutTail(whole, logTailBytes)
	}
	head := cutHead(strings.Join(lines[:logHeadLines], "\n"), logHeadBytes)
	tail := cutTail(strings.Join(lines[len(lines)-logTailLines:], "\n"), logTailBytes)
	return head + "\n" + logMarker + "\n" + tail
}

// cutHead keeps at most n leading bytes of s, ending on a rune boundary.
func cutHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// cutTail keeps at most n trailing bytes of s, starting on a rune boundary.
func cutTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for !utf8.ValidString(s) {
		s = s[1:]
	}
	return s
}
