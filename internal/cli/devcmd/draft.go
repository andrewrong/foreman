package devcmd

import (
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"

	"github.com/andrewrong/foreman/internal/app/draft"
	"github.com/andrewrong/foreman/internal/app/rehearse"
)

// Draft is `foreman draft check|submit` (D-372): the command line and the
// home are this file's, the judgement and the delivery are internal/app/draft's
// (D-469).
func Draft(args []string, stdout, stderr io.Writer) int {
	home, _ := clicore.ForemanHome()
	return draft.Run(home, rehearse.DefaultAcc(), args, stdout, stderr)
}
