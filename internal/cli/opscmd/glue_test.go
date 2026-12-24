package opscmd_test

import (
	"io"

	"github.com/andrewrong/foreman/internal/cli/opscmd"
)

// run is the dispatch of cmd/foreman for the commands of this package, so the
// tests call the command the way the binary would.
func run(args []string, stdout, stderr io.Writer) int {
	rest := args[1:]
	switch args[0] {
	case "answer":
		return opscmd.Answer(rest, stdout, stderr)
	case "agy":
		return opscmd.Agy(rest, stdout, stderr)
	case "note":
		return opscmd.Note(rest, stdout, stderr)
	case "prod":
		return opscmd.Prod(rest, stdout, stderr)
	case "req":
		return opscmd.ReqShow(rest[0], stdout, stderr)
	case "runs":
		return opscmd.Runs(rest, stdout, stderr)
	}
	panic("opscmd test: no command " + args[0])
}
