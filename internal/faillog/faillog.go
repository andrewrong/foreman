// Package faillog tells failure lines from pass lines in the output of the
// common test runners and CI logs, and cuts a long failure text down to what
// shows why it failed (D-539). Every place that shortens a failure reason uses
// Cut, so the failing part is kept the same way everywhere.
package faillog

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// CutNote closes a text that Cut shortened.
const CutNote = "…（已截断）"

var (
	// passRE matches the lines that report one passing test.
	passRE = regexp.MustCompile(`^\s*(?:\(pass\)|--- PASS|ok\s|PASS$|[✓✔√]|\S+::\S+\s+PASSED\b)`)
	// failRE matches the lines that report a failure: bun, go, pytest,
	// vitest/jest, compiler diagnostics and GitHub Actions errors.
	failRE = regexp.MustCompile(`^\s*\(fail\)|^\s*(?i:error)\b|^\s*\d+ fail\b|--- FAIL|^FAIL\b|FAIL |Error|##\[error\]|[✗✘×✕]|●.*›|Failed Tests|panic:|Test Files |Tests +\d|short test summary|=+ FAILURES|^\s*FAILED |\bFAILED\b|^E {3}|^\s*\S+\.\w+:\d+(?::\d+)?: `)
	// listRE matches a line of a findings list ("- [high] a.go:1 problem"),
	// which is a reason and not a log.
	listRE = regexp.MustCompile(`^- \[`)
	// markAdviceRE matches what privguard's explanation of a rule, the end of
	// its line, says about marks.
	markAdviceRE = regexp.MustCompile(`(?m) (?:No marker can exempt it\.|If (?:the line really is|it is a test value)\b.*)$`)
)

// IsPass reports whether line reports a passing test.
func IsPass(line string) bool { return passRE.MatchString(line) }

// IsFailure reports whether line reports a failure; a pass line never does.
func IsFailure(line string) bool { return !IsPass(line) && failRE.MatchString(line) }

// Cut shortens s to at most maxRunes runes and maxLines lines (0 = no line
// limit), keeping what shows why it failed: a first line "== job" stays; then
// the text from the first failure line on (one line before it), or, when no
// line is recognizable, the tail (D-265); a list of findings keeps its head.
// A cut text carries CutNote. Text within the limits is returned as it is.
func Cut(s string, maxRunes, maxLines int) string {
	if utf8.RuneCountInString(s) <= maxRunes && (maxLines <= 0 || strings.Count(s, "\n")+1 <= maxLines) {
		return s
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	fail := -1 // first failure line; a findings list has none (it is no log)
	if !listRE.MatchString(lines[0]) {
		fail = slices.IndexFunc(lines, IsFailure)
	}
	var head []string // the "== job" line above the failure (or the first line)
	for i := max(fail, 0); i >= 0; i-- {
		if strings.HasPrefix(lines[i], "== ") {
			head, lines, fail = lines[i:i+1], lines[i+1:], fail-i-1
			break
		}
	}
	runes, rows := maxRunes-utf8.RuneCountInString(CutNote)-1, maxLines-1
	for _, h := range head {
		runes -= utf8.RuneCountInString(h) + 1
		rows--
	}
	start := max(fail-1, 0) // first kept line; -1: no failure line, keep the tail
	if fail < 0 && !listRE.MatchString(s) {
		start = -1
	}
	var kept []string
	take := func(l string) bool {
		n := utf8.RuneCountInString(l) + 1
		if n > runes || (maxLines > 0 && rows <= 0) {
			return false
		}
		kept = append(kept, l)
		runes -= n
		rows--
		return true
	}
	if start < 0 {
		for i := len(lines) - 1; i >= 0 && take(lines[i]); i-- {
		}
		slices.Reverse(kept)
	} else {
		for i := start; i < len(lines) && take(lines[i]); i++ {
		}
	}
	if len(kept) == 0 && len(lines) > 0 && runes > 1 { // one line longer than the room: cut inside it
		l := []rune(lines[max(start, 0)])
		kept = []string{string(l[:min(len(l), runes-1)])}
	}
	if start < 0 {
		return strings.Join(append(append(head, CutNote), kept...), "\n")
	}
	return strings.Join(append(append(head, kept...), CutNote), "\n")
}

// Reason is s as one short line, for a row that holds one line: a plain reason
// gives its first line cut to maxRunes; a job log ("== job" header) gives the
// header and the failing part joined by " | ", the cut said.
func Reason(s string, maxRunes int) string {
	if strings.HasPrefix(s, "== ") {
		return strings.ReplaceAll(Cut(s, maxRunes, 0), "\n", " | ")
	}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return string([]rune(l)[:min(maxRunes, utf8.RuneCountInString(l))])
		}
	}
	return ""
}

// WithoutMarkAdvice is a text of privguard without its advice to register and
// mark a line: in foreman a mark counts only after the owner approved it (D-723).
func WithoutMarkAdvice(s string) string { return markAdviceRE.ReplaceAllString(s, "") }
