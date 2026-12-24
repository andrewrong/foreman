// Command foreman is the command line entry point.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/ops/cpubudget"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	launch.MaybeRunSession()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// command runs one subcommand; args excludes the subcommand name.
type command func(args []string, stdout, stderr io.Writer) int

// commands is the registry of subcommands: run dispatches through it and the
// leak table test (privguard P5) requires an entry for each name.
func commands() map[string]command {
	return map[string]command{"version": runVersion, "daemon": runDaemon, "status": runStatus,
		"resume": runResume, "continue": runResume, "cancel": runCancel, "answer": runAnswer, "asks": runAsks, "note": runNote, "agy": runAgy, "resume-all": runResumeAll, "req": runReq, "onboard": runOnboard,
		"keeper": runKeeper, "deploy": runDeploy, "restart": runRestart, "stop": runStop, "start": runStart, "logs": runLogs, "result": runResult, "runs": runRuns, "l0": runL0,
		"verify": runVerify, "hook": runHook, "draft": runDraft, "config": runConfig, "ship": runShip, "source": runSource, "prod": runProd, "window": runWindow, "quota": runQuota, "worktree": runWorktree, "privguard": runPrivguard, "web": runWeb, "release": runRelease, "tools": runTools}
}

const usage = "usage: foreman version | daemon | status | resume <req> [--reason <text>] | continue <req> [--reason <text>] | cancel <req> | answer <Q-id> <option-id> [--reason <text>] | asks | note <text> | note list | note done <id> | resume-all | req add <project> <title> | req after add|rm <req> <prereq>... | req priority <req> <P0..P3> | onboard <project> | onboard rehearse <project> | keeper | deploy <service> [commit] | restart <service> | stop <service> | start <service> | logs <service> [--tail N] [--since D] | result check <result.json> | runs waste [--since 24h] | runs time <req> | verify [--full] [--plan] | cpu [--weight auto|light|medium|heavy] -- <command> [args...] | hook pre-commit | draft check <file>... | draft submit <file> | config check [--services <file>] | config propose <service> <key> <value> --reason <text> [--by <name>] | config propose-service <name> --file <toml> --reason <text> [--by <name>] | config proposal <id> | source fetch <owner/repo> --dir <path> | prod [--as <name>] <project> list|log|sql|http|audit | ship [--dry-run] [--check [--with <branch>]...] [--no-deploy] [--only-deploy] [--skip size|deadcode|advisor] [--no-red-check <branch>] <branch>... | worktree sweep [--repo <dir>] [--under <subdir>] [--idle <duration>] [--apply] | privguard scan <dir> | web | window add <id> | window <id> [-c] | window note <id> <text|-> | window list"

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 && args[0] == "gocache" && args[1] == "hold" { // D-599: not in commands(), a hook for scripts
		return shorttmp.RunHold(args[2:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "cpu" { // D-604: the budgeted runner coders prefix tests with
		return cpubudget.Main(args[1:], stdout, stderr)
	}
	if len(args) > 0 {
		if cmd, ok := commands()[args[0]]; ok {
			return cmd(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fmt.Fprintf(stdout, "foreman %s\n", version)
	return 0
}

func runDaemon(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tick := fs.Duration("tick", app.DefaultTick, "pause between scheduler rounds")
	lockWait := fs.Duration("lock-wait", app.DefaultLockWait, "how long to wait for a previous foremand to release the home lock (0 fails at once)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *tick <= 0 || *lockWait < 0 {
		fmt.Fprintln(stderr, "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]")
		return 2
	}
	return app.RunDaemon(context.Background(), os.Getenv("FOREMAN_HOME"), *tick, *lockWait, stdout, stderr)
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman status: FOREMAN_HOME is not set")
		return 1
	}
	// Only the owner reads it: lines holding a secret are replaced, nothing else
	// (D-132).
	var raw bytes.Buffer
	if err := client.Status(context.Background(), home, clock.Real(), time.Local, stages.ProcAlive, &raw); err != nil {
		fmt.Fprintf(stderr, "foreman status: %v\n", err)
		return 1
	}
	text, n, err := app.RedactSecrets(raw.String())
	if err != nil {
		fmt.Fprintf(stderr, "foreman status: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	if n > 0 {
		_, _ = io.WriteString(stdout, app.RedactNotice(n))
	}
	_, _ = io.WriteString(stdout, keepercmd.Status(home))
	return 0
}

// runKeeper is `foreman keeper` (D-136): the owner starts it in a terminal; it
// supervises foremand and the declared services until interrupted.
func runKeeper(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman keeper")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return keepercmd.Run(ctx, os.Getenv("FOREMAN_HOME"), stdout, stderr)
}

// runDeploy is `foreman deploy <service> [commit]`: the owner's deploy, queued
// for the keeper (the first deploy of every service is the owner's).
func runDeploy(args []string, stdout, stderr io.Writer) int {
	takeover := false
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { // D-345: only the owner's own deploy may take over
		if a == "--takeover" {
			takeover = true
		}
		return a == "--takeover"
	})
	if len(args) < 1 || len(args) > 2 || args[0] == "" {
		fmt.Fprintln(stderr, "usage: foreman deploy <service> [commit] [--takeover]")
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman deploy: FOREMAN_HOME is not set")
		return 1
	}
	sha := ""
	if len(args) == 2 {
		sha = args[1]
	}
	if err := keepercmd.RequestDeploy(home, args[0], sha, takeover); err != nil {
		fmt.Fprintf(stderr, "foreman deploy: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "已提交 %s 的部署请求；结果见 foreman status 或 keeper 的输出\n", args[0])
	return 0
}

// wantsHelp reports whether args ask for usage (-h or --help), which must
// print it and do nothing (D-590).
func wantsHelp(args []string) bool {
	return slices.Contains(args, "-h") || slices.Contains(args, "--help")
}

// lifecycleUsage is the Chinese usage of restart, start and stop (D-590).
func lifecycleUsage(verb string) string {
	return "用法：foreman " + verb + " <服务名>（必须写明服务名；重启 foreman 自己要写 foreman restart " + deploy.SelfName + "）"
}

// runRestart is `foreman restart <service>` (D-161, D-590): restart a service,
// foremand included only when named, on the version it runs, through the
// keeper's drain path (never kill foremand directly, D-140).
func runRestart(args []string, stdout, stderr io.Writer) int {
	return runLifecycle("restart", keepercmd.RequestRestart, "已提交 %s 的重启请求：keeper 会先让它排空、做完手头的 Run，再重启并检查健康；结果见 foreman status 或 keeper 的输出\n", args, stdout, stderr)
}

// runStop and runStart are `foreman stop|start <service>` (D-208, D-478): the
// owner stops a keeper-managed service (host, external or docker) until start,
// or brings it back.
func runStop(args []string, stdout, stderr io.Writer) int {
	return runLifecycle("stop", keepercmd.RequestStop, "已提交 %s 的停止请求；结果见 foreman status 或 keeper 的输出\n", args, stdout, stderr)
}

func runStart(args []string, stdout, stderr io.Writer) int {
	return runLifecycle("start", keepercmd.RequestStart, "已提交 %s 的启动请求；结果见 foreman status 或 keeper 的输出\n", args, stdout, stderr)
}

func runLifecycle(name string, req func(home, service string) error, done string, args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprintln(stdout, lifecycleUsage(name))
		return 0
	}
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(stderr, lifecycleUsage(name))
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintf(stderr, "foreman %s: FOREMAN_HOME is not set\n", name)
		return 1
	}
	if err := req(home, args[0]); err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	fmt.Fprintf(stdout, done, args[0])
	return 0
}

// runReq is `foreman req add <project> <title>` (D-124 ②): a requirement of a
// tracking-only project, created by the daemon.
func runReq(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 4 && args[0] == "after" && (args[1] == "add" || args[1] == "rm") {
		return runSocket("req after", func(ctx context.Context, socket string) (string, error) {
			return client.ReqAfter(ctx, socket, args[1], args[2], args[3:])
		}, stdout, stderr)
	}
	if len(args) == 3 && args[0] == "priority" {
		return runSocket("req priority", func(ctx context.Context, socket string) (string, error) {
			return client.ReqPriority(ctx, socket, args[1], args[2])
		}, stdout, stderr)
	}
	if len(args) == 1 && args[0] != "" && args[0] != "add" && args[0] != "after" && args[0] != "priority" {
		return runReqShow(args[0], stdout, stderr)
	}
	if len(args) != 3 || args[0] != "add" || args[1] == "" || args[2] == "" {
		fmt.Fprintln(stderr, `usage: foreman req add <project> "<title>" | foreman req after add|rm <req> <prereq>... | foreman req priority <req> <P0..P3> | foreman req <req-id>`)
		return 2
	}
	return runSocket("req", func(ctx context.Context, socket string) (string, error) {
		return client.AddRequirement(ctx, socket, args[1], args[2])
	}, stdout, stderr)
}

// runOnboard is `foreman onboard <project>` (D-127): the daemon runs the
// onboarding privacy checks now and the report is printed by OB id. The text is
// for the owner, so only secrets are redacted from it (D-132).
func runOnboard(args []string, stdout, stderr io.Writer) int {
	ask := client.Onboard
	if len(args) == 2 && args[0] == "rehearse" { // D-425: the onboarding rehearsal
		ask, args = client.OnboardRehearse, args[1:]
	}
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(stderr, "usage: foreman onboard [rehearse] <project>")
		return 2
	}
	home := os.Getenv("FOREMAN_HOME")
	if home == "" {
		fmt.Fprintln(stderr, "foreman onboard: FOREMAN_HOME is not set")
		return 1
	}
	msg, err := ask(context.Background(), server.SocketPath(home), args[0])
	if err != nil {
		fmt.Fprintf(stderr, "foreman onboard: %v\n", err)
		return 1
	}
	text, n, err := app.RedactSecrets(msg)
	if err != nil {
		fmt.Fprintf(stderr, "foreman onboard: %v\n", err)
		return 1
	}
	_, _ = io.WriteString(stdout, text)
	if n > 0 {
		_, _ = io.WriteString(stdout, app.RedactNotice(n))
	}
	return 0
}

// runResume (also `foreman continue`, for a requirement handed off to the owner) and runCancel answer the held requirement's ask through the
// daemon's socket (D-110 3); they refuse when no daemon answers.
func runResume(args []string, stdout, stderr io.Writer) int {
	var pos []string
	reason := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--reason" && i+1 < len(args) {
			reason = strings.TrimSpace(args[i+1])
			i++
			continue
		}
		pos = append(pos, args[i])
	}
	if len(pos) != 1 || pos[0] == "" {
		fmt.Fprintln(stderr, "usage: foreman resume|continue <requirement id> [--reason <text>]")
		return 2
	}
	// D-441: the reason is guidance for the requirement's next coder Run.
	return runSocket("resume", func(ctx context.Context, socket string) (string, error) {
		return client.Resume(ctx, socket, pos[0], reason)
	}, stdout, stderr)
}

func runCancel(args []string, stdout, stderr io.Writer) int {
	return runReqCommand("cancel", client.Cancel, args, stdout, stderr)
}

func runAsks(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman asks")
		return 2
	}
	return runSocket("asks", client.Asks, stdout, stderr)
}

func runResumeAll(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: foreman resume-all")
		return 2
	}
	return runSocket("resume-all", func(ctx context.Context, socket string) (string, error) {
		return client.ResumeAll(ctx, socket)
	}, stdout, stderr)
}

func runReqCommand(name string, do func(ctx context.Context, socket, req string) (string, error), args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintf(stderr, "usage: foreman %s <requirement id>\n", name)
		return 2
	}
	return runSocket(name, func(ctx context.Context, socket string) (string, error) { return do(ctx, socket, args[0]) }, stdout, stderr)
}

func runSocket(name string, do func(ctx context.Context, socket string) (string, error), stdout, stderr io.Writer) int {
	home, err := foremanHome()
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	return runSocketAt(name, server.SocketPath(home), do, stdout, stderr)
}

// runSocketAt runs one call over the given socket and prints its answer or
// its error.
func runSocketAt(name, socket string, do func(ctx context.Context, socket string) (string, error), stdout, stderr io.Writer) int {
	msg, err := do(context.Background(), socket)
	if err != nil {
		fmt.Fprintf(stderr, "foreman %s: %v\n", name, err)
		return 1
	}
	fmt.Fprintln(stdout, msg)
	return 0
}
