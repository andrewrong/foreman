package services

import (
	"regexp"
	"strings"
)

var (
	// logfmtLevel and jsonLevel read a structured level field; leadLevel reads
	// a level word that opens the line, after an optional timestamp and
	// brackets ("ERROR boom", "[WARN] x", "2026-12-16 10:00:00 INFO x").
	logfmtLevel = regexp.MustCompile(`(?:^|\s)level="?([A-Za-z]+)`)
	jsonLevel   = regexp.MustCompile(`"level"\s*:\s*"([A-Za-z]+)"`)
	leadLevel   = regexp.MustCompile(`(?i)^\s*(?:\d\S*(?:\s+\d\S*)?\s+)?\[?(trace|debug|info|notice|warn|warning|error|fatal|panic)\]?(?:[\s:]|$)`)
	// counter is a key=value pair whose key names an error and whose value
	// says there was none (error=0, run_err=none, err=nil): a summary, not a
	// failure.
	counter = regexp.MustCompile(`(?i)\b\w*(?:error|err|panic|fatal)s?=(?:\d+|none|nil|null|false|"")(?:\s|$)`)
)

// CountsAsError says whether error_spike counts the log line (D-486). A
// service's own error_pattern is applied to every line as written. With the
// default pattern a line that carries a level counts only when that level is
// error, fatal or panic, whatever its message says; a line without a level
// counts on the error words, with counters like error=0 taken out first.
func (c Check) CountsAsError(line []byte) bool {
	if c.ErrorPattern != "" {
		return c.ErrorRe.Match(line)
	}
	for _, re := range []*regexp.Regexp{logfmtLevel, jsonLevel, leadLevel} {
		if m := re.FindSubmatch(line); m != nil {
			return isErrorLevel(string(m[1]))
		}
	}
	return c.ErrorRe.Match(counter.ReplaceAll(line, []byte(" ")))
}

func isErrorLevel(l string) bool {
	switch strings.ToLower(l) {
	case "error", "fatal", "panic":
		return true
	}
	return false
}
