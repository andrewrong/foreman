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

// The affected package list differs between attempts and can be very long: it
// must neither split one failure into two signatures nor use up the room of the
// error line; ok lines of passing packages are never the reason (D-138 1).
func TestFailureSignatureIgnoresPackageList(t *testing.T) {
	pkgs := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(" ./internal/some/long/package/path" + strings.Repeat("x", i%7) + "/sub")
		}
		return b.String()
	}
	log := func(list, out string) string {
		return l0Header + "$ go test" + list + "\n" + out + "exit status 1\n"
	}
	undefined := "./a.go:12:3: undefined: foo\n"
	one := FailureSignature(nil, log(pkgs(2), undefined))
	if two := FailureSignature(nil, log(pkgs(40), undefined)); two != one {
		t.Errorf("same error, two package lists: %q vs %q", two, one)
	}
	other := FailureSignature(nil, log(pkgs(40), "./b.go:9:1: undefined: bar\n"))
	if other == one {
		t.Errorf("two errors behind a long package list share %q", one)
	}
	if got := FailureSignature(nil, log(" github.com/x/y/internal/z/...", undefined)); got != one {
		t.Errorf("module path list: %q vs %q", got, one)
	}

	// go run keeps its program; the base revision argument does not matter
	r1 := FailureSignature(nil, l0Header+"$ go run ./scripts/ratchet --base 0123456789abcdef0123\nboom: x\n")
	r2 := FailureSignature(nil, l0Header+"$ go run ./scripts/ratchet --base fedcba9876543210fedc\nboom: x\n")
	h := FailureSignature(nil, l0Header+"$ go run ./scripts/hygiene --base 0123456789abcdef0123\nboom: x\n")
	if r1 != r2 || r1 == h {
		t.Errorf("go run signatures: %q %q %q", r1, r2, h)
	}

	// ok lines of packages named like a failure are not the reason
	mixed := "ok  \tgithub.com/x/internal/app/failure\t0.3s\n?   \tgithub.com/x/internal/errors [no test files]\n" +
		"--- FAIL: TestReal (0.00s)\n    real_test.go:5: wrong\nFAIL\tgithub.com/x/internal/real\t0.1s\n"
	if got := FailureReason(l0Header + "$ go test ./...\n" + mixed); got != "go test: --- FAIL: TestReal (.s)" {
		t.Errorf("reason with ok lines = %q", got)
	}
	_, lines := FailureDetail(l0Header + "$ go test ./...\nok  \tgithub.com/x/internal/app/failure\t0.3s\nexit status 1\n")
	if len(lines) != 1 || lines[0] != "exit status 1" {
		t.Errorf("an ok line became the reason: %q", lines)
	}
}
