package devcmd

import (
	"context"
	"fmt"
	"github.com/andrewrong/foreman/internal/cli/clicore"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// Window is `foreman window` (D-372): the wiring of the real process
// boundary; the command itself is internal/ops/window.
func Window(args []string, stdout, stderr io.Writer) int {
	env, err := WindowEnv(stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "foreman window: %v\n", err)
		return 1
	}
	return window.Main(args, env)
}

// WindowEnv is the real process boundary of `foreman window`, as production
// wires it.
func WindowEnv(stdout, stderr io.Writer) (window.Env, error) {
	exe, err := os.Executable()
	if err != nil {
		return window.Env{}, err
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return window.Env{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return window.Env{}, err
	}
	home, _ := clicore.ForemanHome() // "" lets window.Main report the missing home
	return window.Env{
		Home: home, UserHome: user, Exe: exe, Cwd: cwd, TmpRoot: tmpRootOf(home), ModelEnv: modelEnvOf(home), Environ: os.Environ(),
		Pid: os.Getpid(), Alive: processAlive, // the session follower ends with this process (D-517)
		Socket: server.SocketPath,
		Fetch: func(ctx context.Context, repo, dir, branch string) (bool, error) {
			token, _ := readSourceToken(home) // none: the fetch goes without a credential
			return git.GitHubFetcher(home, token)(ctx, repo, dir, branch)
		},
		Notes:    func() (string, error) { return daemonNotes(home) },
		LookPath: exec.LookPath,
		Output: func(name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // real-clock: bounds a hung claude or herdr command
			defer cancel()
			return exec.CommandContext(ctx, name, args...).Output()
		},
		Exec: func(path string, argv, env []string, dir string) error {
			if err := os.Chdir(dir); err != nil {
				return err
			}
			return syscall.Exec(path, argv, env)
		},
		Start: func(path string, argv, env []string, dir string) error {
			c := exec.Command(path, argv[1:]...)
			c.Env, c.Dir = env, dir
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // outlives the pane's exec and its tty
			if err := c.Start(); err != nil {
				return err
			}
			return c.Process.Release()
		},
		Stdin: os.Stdin, Stdout: stdout, Stderr: stderr,
	}, nil
}

// processAlive tells whether pid still runs: signal 0 only probes. EPERM means
// it exists (D-517).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// tmpRootOf is runtime.toml tmp_root (D-514), "" when it is not set or the
// configuration cannot be read: the window then keeps using /tmp.
func tmpRootOf(home string) string {
	if home == "" {
		return ""
	}
	cfg, err := schema.Load(home)
	if err != nil {
		return ""
	}
	return cfg.Runtime.TmpRoot
}

// modelEnvOf is runtime.toml [models] as claude's variables (D-582); a file
// that does not load maps nothing, as for tmpRootOf.
func modelEnvOf(home string) map[string]string {
	if home == "" {
		return nil
	}
	cfg, err := schema.Load(home)
	if err != nil {
		return nil
	}
	return cfg.Runtime.Models.Env()
}

// daemonNotes asks the daemon for the open main notes (D-378); ops may not
// import api, so the window command gets it injected.
func daemonNotes(home string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // real-clock: bounds an unresponsive daemon
	defer cancel()
	return client.NoteList(ctx, server.SocketPath(home))
}
