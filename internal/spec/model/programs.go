package model

import "strings"

// shellBuiltins are first words that never need a program on the PATH (D-309).
func isShellBuiltin(w string) bool {
	switch w {
	case "cd", "test", "[", "[[", "true", "false", ":", "export", "echo", "set", "unset", "exit", "read",
		"source", ".", "printf", "pwd", "eval", "exec", "type", "command", "wait", "umask", "shift", "trap":
		return true
	}
	return false
}

// AcceptancePrograms are the programs an acceptance command starts (D-309): the
// first word of each `&&`, `||`, `;` or `|` segment, after leading VAR=value
// assignments, without shell builtins (cd, test, [, true, export, echo, ...) and
// without words that are paths (./run.sh, /usr/bin/x), whose lookup is not the
// PATH's. Each program appears once, in order of first use.
func AcceptancePrograms(cmd string) []string {
	var out []string
	seen := map[string]bool{}
	for _, seg := range shellSegments(cmd) {
		toks := shellWords(seg)
		for len(toks) > 0 && strings.Contains(toks[0], "=") && !strings.HasPrefix(toks[0], "-") {
			toks = toks[1:]
		}
		if len(toks) == 0 {
			continue
		}
		p := toks[0]
		if isShellBuiltin(p) || strings.Contains(p, "/") || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
