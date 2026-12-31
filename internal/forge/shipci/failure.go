package shipci

import (
	"regexp"
	"strings"

	"github.com/andrewrong/privguard"
)

const (
	maxFailureLines = 40  // of one job
	maxMessageLines = 10  // of one failed test
	maxMessageRunes = 400 // of one message line
)

var (
	stampRE   = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[\d:.]+Z `) // GitHub puts the time before every line
	runRE     = regexp.MustCompile(`^=== (?:RUN|NAME|CONT|PAUSE) +(\S+)`)
	resultRE  = regexp.MustCompile(`^\s*--- (FAIL|PASS|SKIP): (\S+)`)
	messageRE = regexp.MustCompile(`^\s+\S+\.go:\d+: `)
)

// failureLines keeps the lines of a job log that name a failure (go test and
// build errors), capped so a huge log stays readable. A failed test's own
// message lines follow its line, masked (D-722).
func failureLines(log string) []string {
	lines := strings.Split(log, "\n")
	said, isMessage := testMessages(lines)
	var out []string
	for i, l := range lines {
		if isMessage[i] {
			continue
		}
		if strings.Contains(l, "--- FAIL") || strings.Contains(l, "FAIL\t") || strings.Contains(l, "panic:") ||
			strings.Contains(l, "##[error]") || strings.Contains(l, ".go:") && strings.Contains(l, "error") {
			out = append(out, l)
		}
		if m := resultRE.FindStringSubmatch(stampRE.ReplaceAllString(l, "")); m != nil && m[1] == "FAIL" {
			out = append(out, said[m[2]]...)
			delete(said, m[2]) // a test of the same name in another package has none left to show
		}
		if len(out) >= maxFailureLines {
			return out[:maxFailureLines]
		}
	}
	return out
}

// testMessages returns the first lines each test logged, by test, and which
// lines of the log those are: go test prints them before the test's result with
// -v, under the last "===" line, and after it without.
func testMessages(lines []string) (said map[string][]string, isMessage []bool) {
	said, isMessage = map[string][]string{}, make([]bool, len(lines))
	test, in := "", false // in: this line may go on with the message before it
	for i, l := range lines {
		l = strings.TrimRight(stampRE.ReplaceAllString(l, ""), "\r")
		if m := runRE.FindStringSubmatch(l); m != nil {
			test, in = m[1], false
			continue
		}
		if m := resultRE.FindStringSubmatch(l); m != nil {
			test, in = m[2], false
			continue
		}
		in = test != "" && (messageRE.MatchString(l) || in && strings.HasPrefix(l, "    "))
		if isMessage[i] = in; in && len(said[test]) < maxMessageLines {
			r := []rune(privguard.Redact(l))
			said[test] = append(said[test], string(r[:min(len(r), maxMessageRunes)]))
		}
	}
	return said, isMessage
}
