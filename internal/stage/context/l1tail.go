package context

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/privguard"
)

const (
	maxTailJobs  = 3    // failed jobs whose log goes into the finding
	maxTailLines = 80   // PF-CTX: log tail lines in total
	maxTailChars = 8000 // findings.log_tail CHECK
)

var (
	ansiRE  = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	stampRE = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z ?`)
)

// postJobLine starts the post-job cleanup GitHub appends after the last step.
const postJobLine = "Post job cleanup."

// cleanLog strips the GitHub timestamp prefix of each line and ANSI colors.
func cleanLog(log string) string {
	return stampRE.ReplaceAllString(ansiRE.ReplaceAllString(log, ""), "")
}

// jobTail picks at most max informative lines of a cleaned job log: the lines
// around failure lines, or the last lines of the failing step when there is
// none. Lines that report a passing test and the post-job cleanup never go in
// (D-539).
func jobTail(log string, max int) []string {
	var lines []string
	for _, l := range strings.Split(log, "\n") {
		if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) == postJobLine && len(lines) > 0 {
			break
		} else if l != "" && !faillog.IsPass(l) {
			lines = append(lines, l)
		}
	}
	keep := make([]bool, len(lines))
	found := false
	for i, l := range lines {
		if faillog.IsFailure(l) {
			found = true
			for j := maxInt(0, i-1); j <= minInt(len(lines)-1, i+3); j++ {
				keep[j] = true
			}
		}
	}
	var out []string
	for i, l := range lines {
		if keep[i] || !found {
			out = append(out, l)
		}
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// logTail builds the redacted log tail of the failed jobs (the first
// maxTailJobs with a readable log) from their cleaned logs; "" if there is none.
func logTail(failed []ops.CheckRun, logs map[int64]string) string {
	var jobs []ops.CheckRun
	for _, c := range failed {
		if _, ok := logs[c.ID]; ok && len(jobs) < maxTailJobs {
			jobs = append(jobs, c)
		}
	}
	if len(jobs) == 0 {
		return ""
	}
	per := (maxTailLines - len(jobs)) / len(jobs) // a header line per job
	var out []string
	for _, c := range jobs {
		out = append(out, "== "+c.Name)
		out = append(out, jobTail(logs[c.ID], per)...)
	}
	text := privguard.Redact(strings.Join(out, "\n"))
	if len(text) > maxTailChars {
		text = text[len(text)-maxTailChars:]
		for !utf8.RuneStart(text[0]) { // do not start inside a rune
			text = text[1:]
		}
	}
	return text
}
