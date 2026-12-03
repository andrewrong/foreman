package model

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// SessionTailBytes is how much of the end of a failed session's output is kept
// in the run record (D-200).
const SessionTailBytes = 4096

// FailureKind is the class of a known failure of the external tools a session
// runs on (the model CLI, its API, the sandbox launcher), read from the end of
// the session's output (D-200). Empty means unknown.
type FailureKind string

const (
	FailQuota      FailureKind = "quota"            // 429, usage limit, rate_limit_error: wait for the window, not the step's fault
	FailOverloaded FailureKind = "api_overloaded"   // 529, overloaded, 5xx: transient, one rerun then the infra backoff
	FailAuth       FailureKind = "auth"             // credential expired or missing: only the owner can fix it
	FailContext    FailureKind = "context_too_long" // prompt or context too long: the same launch fails the same way
	FailSandbox    FailureKind = "sandbox"          // the launcher or sandbox could not start the session: environment
)

// code matches an HTTP status next to a word that says it is one, so a number
// in model output (a line number, a count) is not taken for a status.
func code(codes string) string {
	return `(?:status|error|code|http|api)\D{0,16}\b(?:` + codes + `)\b`
}

func failurePatterns() []struct {
	kind FailureKind
	re   *regexp.Regexp
} {
	re := func(s string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + s) }
	// The order is the precedence: a context overflow or a limit outranks the 5xx
	// words the same message may also carry.
	return []struct {
		kind FailureKind
		re   *regexp.Regexp
	}{
		{FailContext, re(`prompt is too long|context[ _](length|window)[ _a-z]{0,20}(exceed|limit)|exceeds? the (maximum )?context|maximum context length|too many tokens|request_too_large|input is too long`)},
		{FailQuota, re(`rate_limit_error|usage limit|hit your .{0,40}limit|too many requests|rate limit|credit balance is too low|insufficient credits?|out of credits|` + code(`429`))},
		{FailAuth, re(`not logged in|please run /login|invalid api key|invalid x-api-key|authentication_error|authentication failed|(oauth )?token (has )?(expired|revoked)|credentials? (have |has )?expired|unauthorized|` + code(`401`))},
		{FailSandbox, re(`launcher did not record pid\.json|operation not permitted|sandbox-exec|sandbox_apply|^launcher:|\nlauncher:`)},
		{FailOverloaded, re(`overloaded|internal server error|service unavailable|bad gateway|gateway time-?out|"type"\s*:\s*"api_error"|` + code(`500|502|503|504|529`))},
	}
}

// ClassifyFailure returns the known failure class of the output text, or "".
func ClassifyFailure(text string) FailureKind {
	for _, p := range failurePatterns() {
		if p.re.MatchString(text) {
			return p.kind
		}
	}
	return ""
}

// TailFile returns the last max bytes of the file (cut to a character
// boundary), or "" when it cannot be read.
func TailFile(path string, max int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	if off := fi.Size() - int64(max); off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			return ""
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(max)))
	if err != nil {
		return ""
	}
	for len(b) > 0 && !utf8.Valid(b) && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return strings.TrimSpace(string(b))
}

// SessionTail is the end of what a failed session left in runDir: the tail of
// stderr.log, or of stdout.log when stderr is empty; from names the file.
// kind is the failure class read from either file (stderr first), "" when
// neither names a known one (stdout: its last line only). The text is not redacted.
func SessionTail(runDir string) (tail, from string, kind FailureKind) {
	errTail := TailFile(filepath.Join(runDir, "stderr.log"), SessionTailBytes)
	outTail := TailFile(filepath.Join(runDir, "stdout.log"), SessionTailBytes)
	// Only the last line of the stream is judged: earlier lines are the model's own
	// text, which may talk about rate limits without being one.
	last := outTail
	if i := strings.LastIndex(outTail, "\n"); i >= 0 {
		last = outTail[i+1:]
	}
	if kind = ClassifyFailure(errTail); kind == "" {
		kind = ClassifyFailure(last)
	}
	if errTail != "" {
		return errTail, "stderr", kind
	}
	return outTail, "stdout", kind
}
