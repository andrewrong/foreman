package check

import (
	"regexp"
	"strings"
)

// EnvDetailPrefix starts the Detail of an infra event that is an environment-class
// failure (D-105 ①), telling it from a command that could not start or was killed.
const EnvDetailPrefix = "environment: "

// envSignatures are the log fragments of an L0 failure that the sandbox or the
// machine caused rather than the code under test (D-105 ①); kept small on
// purpose, matched case-insensitively over the whole log.
func envSignatures() []string {
	return []string{
		// The kernel sandbox refused a file or network operation (EPERM).
		"operation not permitted",
		// A unix socket path over the 104-byte (macOS) limit: TMPDIR too long (D-102).
		"socket path too long",
		// The sandbox proxy refused a host that is not on the allowlist.
		"blocked by network allowlist",
	}
}

// dialDownRE: a database or service that is not there (D-296).
var dialDownRE = regexp.MustCompile(`dial (?:unix|tcp)[^\n]*(?:no such file or directory|connection refused)`)

// EnvSignature returns the first environment signature the log contains, or
// "" when its failure is not environment-class.
func EnvSignature(log string) string {
	low := strings.ToLower(log)
	for _, s := range envSignatures() {
		if strings.Contains(low, s) {
			return s
		}
	}
	if dialDownRE.MatchString(low) {
		return "service unreachable (dial)"
	}
	return ""
}
