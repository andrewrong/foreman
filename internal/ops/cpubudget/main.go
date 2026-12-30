package cpubudget

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

const usage = "usage: foreman cpu [--weight auto|light|medium|heavy] -- <command> [args...]"

// Main serves "foreman cpu [--weight w] -- <cmd...>": it runs cmd with the
// caller's streams and environment after the CPU budget granted its slots, under
// nice, and returns cmd's exit status (2 for bad usage, 127 when it cannot start).
func Main(args []string, stdout, stderr io.Writer) int {
	w := Auto
	if len(args) >= 2 && args[0] == "--weight" {
		var ok bool
		if w, ok = ParseWeight(args[1]); !ok {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		args = args[2:]
	}
	if len(args) < 2 || args[0] != "--" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	defer shorttmp.ShareGoCache(cmd)() // the child holds its own copy; ours closes after Wait
	b := Default(clock.Real())
	b.Notice = stderr
	job, err := b.Prepare(ctx, cmd, w)
	if err != nil {
		fmt.Fprintln(stderr, "foreman cpu:", err)
		return 130
	}
	if err := cmd.Start(); err != nil {
		job.Release()
		fmt.Fprintln(stderr, "foreman cpu:", err)
		return 127
	}
	err = cmd.Wait()
	job.Done()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	}
	return 1
}
