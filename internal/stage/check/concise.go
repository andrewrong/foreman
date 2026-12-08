package check

import (
	"path/filepath"
	"slices"
	"strings"
)

// Linter output flags (D-224). The linters' own options give one line per
// issue without source snippets or colors; nothing is parsed by foreman.
// golangci-lint v2 has --output.text.*; go-arch-lint (1.19) has no one-line
// format, only --output-color, so its output keeps the tool's own layout
// minus the escape codes.
//
// --allow-serial-runners makes a golangci-lint run wait for the tool's global
// lock instead of aborting with "parallel golangci-lint is running" when
// another run (a session's L0 script, another check) is active on the machine.
func golangciConcise() []string {
	return []string{"--allow-serial-runners", "--output.text.print-issued-lines=false", "--output.text.colors=false"}
}

func archLintConcise() []string { return []string{"--output-color=false"} }

// toolAt finds the linter command in argv: the index right after the tool's
// subcommand (where flags may be inserted) and the tool's name; ok is false
// when argv is not a golangci-lint run or go-arch-lint check. The tool may sit
// behind a launcher ("go tool golangci-lint run", "mise exec -- ...").
func toolAt(argv []string) (after int, tool string, ok bool) {
	for i, a := range argv {
		name := filepath.Base(a)
		var subs []string
		switch name {
		case "golangci-lint":
			subs = []string{"run"}
		case "go-arch-lint":
			subs = []string{"check", "c"}
		default:
			continue
		}
		if i+1 < len(argv) && slices.Contains(subs, argv[i+1]) {
			return i + 2, name, true
		}
	}
	return 0, "", false
}

// insertFlags returns argv with flags added after index at, leaving out those
// whose name (before "=") argv already sets.
func insertFlags(argv []string, at int, flags []string) []string {
	var add []string
	for _, f := range flags {
		name, _, _ := strings.Cut(f, "=")
		if !slices.ContainsFunc(argv, func(a string) bool { return a == name || strings.HasPrefix(a, name+"=") }) {
			add = append(add, f)
		}
	}
	if len(add) == 0 {
		return argv
	}
	out := make([]string, 0, len(argv)+len(add))
	out = append(out, argv[:at]...)
	out = append(out, add...)
	return append(out, argv[at:]...)
}

// conciseArgv adds the one-issue-per-line, color-free output flags to a
// golangci-lint run or go-arch-lint check command and leaves every other
// command alone. Used where the check stage and the coder's L0 script build
// the command line, so both show the same issue list (D-224 4).
func conciseArgv(argv []string) []string {
	at, tool, ok := toolAt(argv)
	if !ok {
		return argv
	}
	if tool == "golangci-lint" {
		return insertFlags(argv, at, golangciConcise())
	}
	return insertFlags(argv, at, archLintConcise())
}

// autofixArgv is the --fix form of a golangci-lint run command, for the coder's
// session only: it fixes mechanical findings in the session's worktree before
// the read-only check runs (D-224 1). ok is false for any other command.
func autofixArgv(argv []string) (fix []string, ok bool) {
	at, tool, found := toolAt(argv)
	if !found || tool != "golangci-lint" {
		return nil, false
	}
	return insertFlags(conciseArgv(argv), at, []string{"--fix"}), true
}
