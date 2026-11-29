package check

import "strings"

// EnvDetailPrefix starts the Detail of an infra event that is an
// environment-class failure (D-105 ①), so a caller can tell it from a command
// that could not be started or was killed.
const EnvDetailPrefix = "environment: "

// envSignatures are the log fragments of an L0 failure that the sandbox or the
// machine caused rather than the code under test (D-105 ①). The table is kept
// small on purpose; add a line when a new sandbox denial shows up in a log.
// Matching is case-insensitive over the whole log.
func envSignatures() []string {
	return []string{
		// The kernel sandbox refused a file or network operation (EPERM).
		"operation not permitted",
		// A unix socket path over the 104-byte (macOS) limit, so the test could not
		// bind a socket: the Run's TMPDIR is too long (D-102).
		"socket path too long",
		// The sandbox proxy refused a host that is not on the allowlist.
		"blocked by network allowlist",
	}
}

// EnvSignature returns the first environment signature the log contains, or
// "" when its failure is not environment-class.
func EnvSignature(log string) string {
	low := strings.ToLower(log)
	for _, s := range envSignatures() {
		if strings.Contains(low, s) {
			return s
		}
	}
	return ""
}
