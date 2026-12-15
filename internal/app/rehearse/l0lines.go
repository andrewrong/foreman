package rehearse

import (
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// L0Lines is the L0 argv rows of the project's profile plus the [[ci]] l0
// rows, as shell lines for DryRun (D-425 ③). Each row is shell-quoted
// element by element, so the line runs exactly the argv the L0 runner execs
// (D-463): a `sh -c` row with a quoted $(...) must reach sh unchanged.
func L0Lines(argv [][]string, ci []schema.CICheck) []string {
	var out []string
	for _, a := range argv {
		out = append(out, ShellLine(a, "{affected_go_packages}", "./..."))
	}
	for _, c := range ci {
		if len(c.L0) > 0 {
			out = append(out, ShellLine(c.L0, "{base_sha}", "HEAD"))
		}
	}
	return out
}

// ShellLine joins argv into one POSIX shell line that parses back to the same
// argv, after replacing placeholder with value in every element.
func ShellLine(argv []string, placeholder, value string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shellQuote(strings.ReplaceAll(a, placeholder, value))
	}
	return strings.Join(q, " ")
}

// shellQuote leaves a word of safe characters bare and single-quotes any other.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
