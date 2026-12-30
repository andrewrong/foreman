package configcmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const configCheckUsage = "usage: foreman config check [--services <file>] [<project-file>...] | foreman config propose|propose-service|env-split|env-join|proposal"

// Run is `foreman config check` (D-307): loads the live config of
// FOREMAN_HOME with this binary's own schema, the way the keeper does, and
// exits 0 when it is accepted, 1 (reason on stderr) when it is not. Read-only;
// the keeper runs it on a release before rolling back to it.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 1 && args[0] == "propose" {
		return runPropose(args[1:], stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "propose-service" {
		return runProposeService(args[1:], stdout, stderr)
	}
	if len(args) >= 1 && (args[0] == "env-split" || args[0] == "env-join") {
		return runEnvMove(strings.TrimPrefix(args[0], "env-"), args[1:], stdout, stderr)
	}
	if len(args) >= 1 && args[0] == "proposal" {
		return runProposal(args[1:], stdout, stderr)
	}
	if len(args) < 1 || args[0] != "check" {
		fmt.Fprintln(stderr, configCheckUsage)
		return 2
	}
	args = append([]string(nil), args...)
	// D-377: --services <file> judges a candidate services file.
	var servicesText []byte
	for i := 1; i+1 < len(args); i++ {
		if args[i] == "--services" {
			b, err := os.ReadFile(args[i+1])
			if err != nil {
				fmt.Fprintln(stderr, "foreman config check:", err)
				return 1
			}
			servicesText = b
			args = append(args[:i], args[i+2:]...)
			break
		}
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
	all, eff, err := keepercmd.LoadWithServices(home, candidates, servicesText)
	if err == nil { // D-650: every local_bind sandbox needs these ports to start
		_, err = services.LoopbackPortsOf(all, schema.LoopbackAddrs(eff))
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman config check:", err)
		return 1
	}
	fmt.Fprintln(stdout, "config ok")
	// D-616: leftover CREW_* names are a warning for now, not an error.
	for _, l := range crewWarnings(home, servicesText) {
		fmt.Fprintln(stdout, l)
	}
	// D-323: the admission standard is surfaced here, never enforced.
	for _, l := range app.AdmissionLines(context.Background(), home, eff) {
		fmt.Fprintln(stdout, l)
	}
	if err := schema.HeldByTerms(home, eff); err != nil {
		fmt.Fprintln(stderr, "foreman config check:", err)
		return schema.ExitProjectHeld
	}
	return 0
}
