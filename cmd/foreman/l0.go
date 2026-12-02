package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// runL0 is the hidden "foreman l0 run <plan.json>": the L0 script of a coder
// session calls back into it (D-222). It runs the plan the program wrote at
// session start over the files changed so far and exits 1 if any command failed.
func runL0(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "run" {
		fmt.Fprintln(stderr, "usage: foreman l0 run <plan.json>")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return stagecheck.RunL0Script(ctx, args[1], stdout)
}
