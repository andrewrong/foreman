package main

import (
	"fmt"
	"io"
	"os"
)

const configCheckUsage = "usage: foreman config check"

// runConfig is `foreman config check` (D-307): loads the live config of
// FOREMAN_HOME with this binary's own schema, the way the keeper does, and
// exits 0 when it is accepted, 1 (reason on stderr) when it is not. Read-only;
// the keeper runs it on a release before rolling back to it.
func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "check" {
		fmt.Fprintln(stderr, configCheckUsage)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config check: FOREMAN_HOME is not set")
		return 1
	}
	if _, _, err := loadKeeper(home); err != nil {
		fmt.Fprintln(stderr, "foreman config check:", err)
		return 1
	}
	fmt.Fprintln(stdout, "config ok")
	return 0
}
