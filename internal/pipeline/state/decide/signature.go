package decide

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	hexRunRE     = regexp.MustCompile(`\b[0-9a-fA-F]{7,40}\b`)
	digitsRE     = regexp.MustCompile(`[0-9]+`)
	reasonHint   = regexp.MustCompile(`(?i)fail|error|panic|expected|missing|must|cannot|undefined|denied|invalid`)
	exitStatusRE = regexp.MustCompile(`^exit status \d+$`)
)

const (
	maxSignature  = 200
	commandPrefix = "$ "
	headerPrefix  = "# l0 "
	logGapMarker  = "[... middle of the log omitted ..." // internal/stage/check cuts long logs with this line
	maxErrLines   = 3
)

// FailureDetail reads a failure log for the command that failed and the lines
// that say why. An L0 check log is the "# l0 ..." summary lines, then one
// "$ command" line per command with that command's output under it; a failing
// command ends the log, so it is the last "$" line. The summary lines are
// never a reason, and a lone "exit status N" is one only when nothing better
// follows the command. A log without such a command (another kind of log, or
// a cut log whose failing command line was dropped) has no command, and its
// reason is the first line that reads like a failure, else the first line.
func FailureDetail(log string) (command string, lines []string) {
	var all []string
	for _, l := range strings.Split(log, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, headerPrefix) {
			all = append(all, l)
		}
	}
	last, gap := -1, -1
	for i, l := range all {
		switch {
		case strings.HasPrefix(l, commandPrefix):
			last = i
		case strings.HasPrefix(l, logGapMarker):
			gap = i
		}
	}
	if last < 0 || gap > last {
		for _, l := range all {
			if reasonHint.MatchString(l) {
				return "", []string{l}
			}
		}
		if len(all) > 0 {
			return "", all[:1]
		}
		return "", nil
	}
	command = strings.TrimSpace(all[last][len(commandPrefix):])
	var hinted, plain, exit []string
	for _, l := range all[last+1:] {
		switch {
		case strings.HasPrefix(l, "#"):
		case exitStatusRE.MatchString(l):
			exit = append(exit, l)
		case reasonHint.MatchString(l):
			hinted = append(hinted, l)
		default:
			plain = append(plain, l)
		}
	}
	for _, c := range [][]string{hinted, plain, exit} {
		if len(c) > 0 {
			lines = c
			break
		}
	}
	if len(lines) > maxErrLines {
		lines = lines[:maxErrLines]
	}
	return command, lines
}

// FailureReason is the failing command (when the log names it) and the first
// failure reason of a log tail. Digits and commit hashes are stripped so that
// the same failure on another commit or at another time reads the same.
func FailureReason(logTail string) string {
	cmd, lines := FailureDetail(logTail)
	reason := ""
	if len(lines) > 0 {
		reason = lines[0]
	}
	if cmd != "" {
		reason = cmd + ": " + reason
	}
	reason = hexRunRE.ReplaceAllString(reason, "")
	reason = digitsRE.ReplaceAllString(reason, "")
	reason = strings.Join(strings.Fields(reason), " ")
	return TruncRunes(reason, maxSignature)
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
