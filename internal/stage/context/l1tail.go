package context

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/faillog"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/privguard"
)

const (
	maxTailJobs  = 3    // failed jobs whose log goes into the finding
	maxTailLines = 80   // PF-CTX: log tail lines in total
	maxTailChars = 8000 // findings.log_tail CHECK
	maxLineBytes = 1000 // a longer line is clipped when the excerpt is over a limit
	headLines    = 4    // a cut block keeps its header and first message lines
	omittedLine  = "    [... %d lines omitted ...]"
)

var (
	ansiRE  = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	stampRE = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z ?`)
	// goFailRE matches the header of a failed Go test or subtest; what the
	// test printed follows it, indented deeper.
	goFailRE = regexp.MustCompile(`^\s*--- FAIL:`)
)

// postJobLine starts the post-job cleanup GitHub appends after the last step.
const postJobLine = "Post job cleanup."

// stepExitLine starts the line the runner prints when a step's command fails.
const stepExitLine = "##[error]Process completed with exit code "

// cleanLog strips the GitHub timestamp prefix of each line and ANSI colors.
func cleanLog(log string) string {
	return stampRE.ReplaceAllString(ansiRE.ReplaceAllString(log, ""), "")
}

// tailLine is one line of a job log. dump marks a failed Go test's header and
// output (D-645); header marks the "--- FAIL" line itself.
type tailLine struct {
	text         string
	dump, header bool
}

// jobLines splits a cleaned job log at the post-job cleanup and drops the lines
// that report a passing test (D-539), except inside the output of a failed Go
// test, which lasts while the indentation stays deeper than its header (D-645).
func jobLines(log string) []tailLine {
	var out []tailLine
	outer := -1 // indentation of the outermost open "--- FAIL" line
	for _, l := range strings.Split(log, "\n") {
		if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) == postJobLine && len(out) > 0 {
			break
		} else if l == "" {
			continue
		}
		depth := len(l) - len(strings.TrimLeft(l, " \t"))
		header := goFailRE.MatchString(l)
		dump := header || outer >= 0 && depth > outer
		if !dump {
			outer = -1
		} else if header && (outer < 0 || depth <= outer) {
			outer = depth
		}
		if dump || !faillog.IsPass(l) {
			out = append(out, tailLine{l, dump, header})
		}
	}
	return out
}

// keepSilentSteps marks the output of each failed step that has no recognised
// failure line: a check script often prints its reason as plain lines (D-653).
// The output runs from the end of the step's header group to its exit line.
func keepSilentSteps(lines []tailLine, keep []bool) {
	header, start := false, -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l.text, "##[group]Run "):
			header, start = true, -1
		case header && l.text == "##[endgroup]":
			header, start = false, i+1
		case start >= 0 && strings.HasPrefix(l.text, stepExitLine):
			if !slices.ContainsFunc(lines[start:i], func(o tailLine) bool { return faillog.IsFailure(o.text) }) {
				for j := start; j < i; j++ {
					keep[j] = true
				}
			}
			start = -1
		}
	}
}

// jobTail picks the informative lines of a cleaned job log, at most maxLines
// lines and maxBytes bytes: a failed Go test's whole output, the lines around
// other failure lines and the output of a failed step without any; all lines
// when nothing is recognised.
func jobTail(log string, maxLines, maxBytes int) []string {
	lines := jobLines(log)
	keep := make([]bool, len(lines))
	found := false
	for i, l := range lines {
		keep[i] = keep[i] || l.dump
		if faillog.IsFailure(l.text) {
			found = true
			for j := max(0, i-1); j <= min(len(lines)-1, i+3); j++ {
				keep[j] = true
			}
		}
	}
	keepSilentSteps(lines, keep)
	var out []tailLine
	for i, l := range lines {
		if keep[i] || !found {
			out = append(out, l)
		}
	}
	return fitLines(out, maxLines, maxBytes)
}

// fitLines renders lines within both limits (a line counts its newline). Over a
// limit, the parts (see splitParts) take
// lines in turn, so short ones stay whole and long ones share the rest: a test's
// output from its first lines and its end, other lines from the end. Each gap
// gets one line saying how many lines it left out (D-645).
func fitLines(lines []tailLine, maxLines, maxBytes int) []string {
	text := make([]string, len(lines))
	size := 0
	for i, l := range lines {
		text[i] = l.text
		size += len(l.text) + 1
	}
	if len(lines) <= maxLines && size <= maxBytes {
		return text
	}
	for i := range text {
		if len(text[i]) > maxLineBytes {
			text[i] = strings.ToValidUTF8(text[i][:maxLineBytes], "")
		}
	}
	parts := splitParts(lines)
	keep := make([]bool, len(lines))
	gap := len(fmt.Sprintf(omittedLine, len(lines))) + 1
	used, bytes, gaps := 0, 0, 1
	for k, more := 0, true; more; k++ {
		more = false
		for p, part := range parts {
			if k >= part[1]-part[0] {
				continue
			}
			i := pickOrder(part, k, lines[part[0]].dump)
			split := -1 // how taking line i changes the number of gaps
			if i > 0 && !keep[i-1] {
				split++
			}
			if i < len(lines)-1 && !keep[i+1] {
				split++
			}
			if used+1+gaps+split > maxLines || bytes+len(text[i])+1+(gaps+split)*gap > maxBytes {
				parts[p][1] = part[0] // no room: this part is done
				continue
			}
			keep[i], more = true, true
			used, bytes, gaps = used+1, bytes+len(text[i])+1, gaps+split
		}
	}
	return withGaps(text, keep)
}

// splitParts cuts lines into [from, to) ranges: one per failed test's output
// and one per run of other lines, which also ends at a failed step's exit line
// so that a later step cannot take an earlier one's share (D-653).
func splitParts(lines []tailLine) [][2]int {
	var parts [][2]int
	for i, l := range lines {
		if i == 0 || l.header || l.dump != lines[i-1].dump || strings.HasPrefix(lines[i-1].text, stepExitLine) {
			parts = append(parts, [2]int{i, i})
		}
		parts[len(parts)-1][1] = i + 1
	}
	return parts
}

// pickOrder is the index of the k-th line a part gives up: other lines from the
// end; a test's output its first headLines, then end and head in turn.
func pickOrder(part [2]int, k int, dump bool) int {
	switch {
	case !dump:
		return part[1] - 1 - k
	case k < headLines:
		return part[0] + k
	case (k-headLines)%2 == 0:
		return part[1] - 1 - (k-headLines)/2
	default:
		return part[0] + headLines + (k-headLines)/2
	}
}

// withGaps renders the kept lines, with one marker per run of dropped ones.
func withGaps(text []string, keep []bool) []string {
	var out []string
	left := 0
	for i := range text {
		if !keep[i] {
			left++
			continue
		}
		if left > 0 {
			out, left = append(out, fmt.Sprintf(omittedLine, left)), 0
		}
		out = append(out, text[i])
	}
	if left > 0 {
		out = append(out, fmt.Sprintf(omittedLine, left))
	}
	return out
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
	room := maxTailChars + 1                      // bytes left, each line with its newline
	var out []string
	for i, c := range jobs {
		head := privguard.Redact("== " + c.Name)
		share := room/(len(jobs)-i) - len(head) - 1
		lines := append([]string{head}, jobTail(privguard.Redact(logs[c.ID]), per, share)...)
		for _, l := range lines {
			room -= len(l) + 1
		}
		out = append(out, lines...)
	}
	return strings.Join(out, "\n")
}
