package decide

import (
	"strings"
	"testing"
)

const l0Header = "# l0 go .: 3 changed file(s)\n# l0 python pyside: untouched\n"

// An L0 check log opens with summary lines; the reason is the failing command
// and its error, so two different failing commands never share a signature
// and the same failure on another commit does (D-138 1).
func TestFailureReasonNamesFailingCommand(t *testing.T) {
	ratchet := l0Header + "$ go vet ./...\n$ go test ./...\n$ test -s AGENTS.md\n$ go run ./scripts/ratchet\n" +
		"ratchet: no base revision: pass --base\nexit status 2\n"
	vet := l0Header + "$ go vet ./...\n./a.go:12:3: undefined: foo\nexit status 1\n"
	bare := l0Header + "$ go vet ./...\n$ test -s AGENTS.md\nexit status 1\n"

	sigRatchet := FailureSignature(nil, ratchet)
	if sigRatchet != "check: go run ./scripts/ratchet: ratchet: no base revision: pass --base" {
		t.Errorf("ratchet signature = %q", sigRatchet)
	}
	if strings.Contains(sigRatchet, "l0") {
		t.Errorf("signature carries a summary line: %q", sigRatchet)
	}
	sigVet := FailureSignature(nil, vet)
	if sigVet == sigRatchet {
		t.Fatalf("two different failing commands share the signature %q", sigVet)
	}
	if got := FailureSignature(nil, bare); got != "check: test -s AGENTS.md: exit status" {
		t.Errorf("a command with only an exit status = %q", got)
	}
	if FailureSignature(nil, bare) == sigVet {
		t.Errorf("a bare exit status of another command reads like %q", sigVet)
	}

	// the same failure on another commit and line number reads the same
	again := l0Header + "$ go vet ./...\n./a.go:99:3: undefined: foo\nexit status 1\n"
	if FailureSignature(nil, again) != sigVet {
		t.Errorf("same failure, other line: %q vs %q", FailureSignature(nil, again), sigVet)
	}

	// a cut log whose failing command line was dropped keeps the old reading;
	// a command before the cut is not blamed for the output after it
	cut := l0Header + "$ go vet ./...\n[... middle of the log omitted ...]\nFAIL github.com/x/y 0.1s\n"
	if got := FailureReason(cut); got != "FAIL github.com/x/y .s" {
		t.Errorf("cut log reason = %q", got)
	}
	// logs of another shape are unchanged
	if got := FailureReason("\nboom: x 7\nmore\n"); got != "boom: x" {
		t.Errorf("plain log reason = %q", got)
	}

	cmd, lines := FailureDetail(ratchet)
	if cmd != "go run ./scripts/ratchet" || len(lines) != 1 || lines[0] != "ratchet: no base revision: pass --base" {
		t.Errorf("detail = %q %q", cmd, lines)
	}
}
