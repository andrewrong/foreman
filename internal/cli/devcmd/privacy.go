package devcmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/privreview"
	"github.com/andrewrong/foreman/internal/secrets"
)

// PrivacyAsk is "foreman privacy-ask", the [review] command of privguard for
// the daily privacy review (D-660): one question on stdin, one tool-less model
// call, the bare JSON answer on stdout.
func PrivacyAsk(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman privacy-ask < prompt")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	model, err := consult()
	if err == nil {
		err = privreview.Ask(ctx, model, os.Stdin, stdout, privreview.CostFile())
	}
	if err != nil {
		fmt.Fprintf(stderr, "foreman privacy-ask: %v\n", err)
		return 1
	}
	return 0
}

// consult is claude as the daemon's sessions reach it: the model aliases of
// runtime.toml and the model token.
func consult() (claude.Consult, error) {
	home, err := clicore.ForemanHome()
	if err != nil {
		return claude.Consult{}, err
	}
	eff, err := schema.Load(home)
	if err != nil {
		return claude.Consult{}, err
	}
	token, err := secrets.Read(eff.Runtime.SecretsDir, "claude.token", secrets.Token)
	if err != nil {
		return claude.Consult{}, err
	}
	env := eff.Runtime.Models.Env()
	env[stages.ModelTokenEnv] = token.Reveal()
	return claude.Consult{Env: env}, nil
}
