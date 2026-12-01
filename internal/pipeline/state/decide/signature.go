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
	// passLineRE: what go test prints for a package that did not fail; the
	// package name may match reasonHint (internal/app/failure) and must not
	// become the reason.
	passLineRE = regexp.MustCompile(`^(ok\s|\?\s|PASS$)`)
	// strongRE: lines that are a failure by their shape (a failed test, a
	// failed package, a panic, a compiler or vet error with file:line).
	strongRE = regexp.MustCompile(`^(--- FAIL|FAIL\b|panic:)|^\S+\.\w+:\d+(:\d+)?:`)
)

const (
	maxSignature  = 200
	commandPrefix = "$ "
	headerPrefix  = "# l0 "
	logGapMarker  = "[... middle of the log omitted ..." // internal/stage/check cuts long logs with this line
	maxErrLines   = 3
	maxCommandID  = 60 // runes of the command identity in a signature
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
	var strong, hinted, plain, exit []string
	for _, l := range all[last+1:] {
		switch {
		case strings.HasPrefix(l, "#"), passLineRE.MatchString(l):
		case exitStatusRE.MatchString(l):
			exit = append(exit, l)
		case strongRE.MatchString(l):
			strong = append(strong, l)
		case reasonHint.MatchString(l):
			hinted = append(hinted, l)
		default:
			plain = append(plain, l)
		}
	}
	for _, c := range [][]string{strong, hinted, plain, exit} {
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
	if cmd == "" {
		return TruncRunes(normalize(reason), maxSignature)
	}
	// The command identity is capped on its own, so a long one never uses up
	// the error line's share of the signature.
	id := TruncRunes(normalize(CommandID(cmd)), maxCommandID)
	return id + ": " + TruncRunes(normalize(reason), maxSignature-maxCommandID-2)
}

func normalize(s string) string {
	s = hexRunRE.ReplaceAllString(s, "")
	s = digitsRE.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

// CommandID is a command line without its package arguments: the list of
// affected packages differs between attempts of one step and can be very
// long, but the command is the same. It cuts at the first package-like
// argument (a path with a slash and no file extension, like ./a/b, ./... or a
// module path). A script (a path with an extension) or the program of
// "go run" is kept as the last element, so go run ./scripts/ratchet and go run
// ./scripts/hygiene stay different.
func CommandID(cmd string) string {
	fields := strings.Fields(cmd)
	var out []string
	for i, f := range fields {
		if i > 0 && !strings.HasPrefix(f, "-") && strings.Contains(f, "/") {
			last := f[strings.LastIndex(f, "/")+1:]
			if strings.Contains(last, ".") && last != "..." || containsStr(out, "run") {
				out = append(out, f)
			}
			break
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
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
