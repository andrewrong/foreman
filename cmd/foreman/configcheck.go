package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/config/schema"
)

const configCheckUsage = "usage: foreman config check [<project-file>...]"

// runConfig is `foreman config check` (D-307): loads the live config of
// FOREMAN_HOME with this binary's own schema, the way the keeper does, and
// exits 0 when it is accepted, 1 (reason on stderr) when it is not. Read-only;
// the keeper runs it on a release before rolling back to it.
func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || args[0] != "check" {
		fmt.Fprintln(stderr, configCheckUsage)
		return 2
	}
	// D-348: candidate files are judged as projects/<same name>, read-only.
	var candidates map[string][]byte
	for _, f := range args[1:] {
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintln(stderr, "foreman config check:", err)
			return 1
		}
		if candidates == nil {
			candidates = map[string][]byte{}
		}
		candidates[schema.ProjectsDir+"/"+filepath.Base(f)] = b
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman config check: FOREMAN_HOME is not set")
		return 1
	}
	_, eff, err := loadKeeperWith(home, candidates)
	if err != nil {
		fmt.Fprintln(stderr, "foreman config check:", err)
		return 1
	}
	fmt.Fprintln(stdout, "config ok")
	// D-323: the admission standard is surfaced here, never enforced.
	for _, l := range app.AdmissionLines(context.Background(), home, eff) {
		fmt.Fprintln(stdout, l)
	}
	return 0
}
