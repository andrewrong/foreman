package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/prod/tools"
)

// runLogs is `foreman logs <service> [--tail N] [--since D]` (D-478): the log
// of any keeper-managed service. A host or external service is its
// <dir>/logs/<name>.log, a docker one the logs of its compose project; an
// install service has no process and so no log. Nothing is redacted: this is
// the owner's own command on the owner's machine.
func runLogs(args []string, stdout, stderr io.Writer) int {
	return runLogsAt(clock.Real(), args, stdout, stderr)
}

// runLogsAt is runLogs with the clock that --since counts back from.
func runLogsAt(clk clock.Clock, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tail := fs.Int("tail", 100, "newest lines to show")
	since := fs.String("since", "", "only lines at or after a duration back (2h, 1d) or a time")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "usage: foreman logs <service> [--tail N] [--since D]")
		return 2
	}
	name := args[0]
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *tail < 1 {
		fmt.Fprintln(stderr, "usage: foreman logs <service> [--tail N] [--since D]")
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman logs: FOREMAN_HOME is not set")
		return 1
	}
	out, err := serviceLog(context.Background(), clk, home, name, *tail, *since)
	if err != nil {
		fmt.Fprintf(stderr, "foreman logs: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, out)
	return 0
}

func serviceLog(ctx context.Context, clk clock.Clock, home, name string, tail int, since string) (string, error) {
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		return "", err
	}
	s := all[name]
	if s == nil {
		return "", fmt.Errorf("没有声明的服务 %s", name)
	}
	if s.IsInstall() {
		return "", fmt.Errorf("服务 %s 是安装型服务，没有进程，也就没有日志", name)
	}
	from, err := tools.ParseSince(since, clk.Now())
	if err != nil {
		return "", err
	}
	if s.Way == "docker" {
		way := &dockerway.Way{Runner: dockerway.ExecRunner{}, Clock: clk, SecretsDir: eff.Runtime.SecretsDir}
		return way.Logs(ctx, s, tail, from)
	}
	lines, err := tools.ReadLog(supervise.Spec{Name: s.Name, Dir: s.Dir}.LogPath(), from, tail)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("服务 " + name + " 还没有日志文件，或读不出来")
		}
		return "", fmt.Errorf("服务 %s 的日志读取失败：%w", name, err)
	}
	return strings.Join(lines, "\n") + "\n", nil
}
