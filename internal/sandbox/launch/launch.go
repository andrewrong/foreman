// Package launch wraps an argv into an srt invocation. There is no shell
// interpolation: argv is passed to srt as separate arguments after "--".
package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
	"github.com/andrewrong/foreman/internal/spec/suite"
)

// Spec is a fully resolved process to start.
type Spec struct {
	Path   string
	Args   []string // excluding Path
	Env    []string // complete environment; nothing is inherited
	Dir    string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Lease pins the warm cache version the process reads (D-178). The
	// launcher releases it when the process has been waited for, or hands the
	// descriptor to a detached session.
	Lease *Lease
	// Skip: nothing is started; the command counts as done (D-180).
	Skip bool
}

// Exit describes how a process ended.
type Exit struct {
	Code     int // -1 when killed by a signal
	Signaled bool
	// CPU is the user+system time of the process and of the descendants it
	// waited for (D-641); those it left behind are not counted.
	CPU time.Duration
}

// Process is a started process.
type Process interface {
	Pid() int
	Wait() (Exit, error)
	Kill() error
}

// Runner starts processes; injectable for tests.
type Runner interface {
	Start(ctx context.Context, s Spec) (Process, error)
}

// IO carries optional standard streams for the sandboxed process.
type IO struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// ExtraEnv are the environment additions of a harness Invocation
	// (api.Invocation.Env). They are appended to the policy environment; a
	// name the policy environment already sets is refused, so an adapter
	// cannot override HOME, TMPDIR, PATH or a credential.
	ExtraEnv map[string]string
	// NoGoCache gives the process empty GOCACHE and GOMODCACHE instead of
	// clones of the project's warm cache: for processes that never run go
	// (the scripted model adapter), where a clone is pure cost.
	NoGoCache bool
	// Nice starts the whole process (srt and everything it runs) at a lower
	// CPU priority (nice -n 10, D-104). It is applied outside the sandbox: a
	// sandboxed process may not call setpriority.
	Nice bool
	// Dir is the working directory, relative to the policy's SessionRepo ("" or
	// "." means the repo itself): the root of a language profile (D-135). It
	// must stay inside the repo.
	Dir string
	// SkipIfLinked makes the command a no-op when the node_modules of Dir was
	// linked into the checkout for this Run (D-180): the install it stands for has
	// nothing left to do. Set for prepare steps only; Start honours it.
	SkipIfLinked bool
	// Cleanup, if set, learns the started process, so its End also ends every
	// descendant of the command's session, wherever it forked to (D-442).
	Cleanup *Cleanup
}

// NicePath is nice(1), which lowers the priority of a process started with
// IO.Nice.
const NicePath = "/usr/bin/nice"

// Launcher starts sandboxed processes.
type Launcher struct {
	SrtPath string
	// SrtSysvPath is the srt build whose seatbelt profile also allows
	// ipc-sysv-shm and ipc-sysv-sem (sandbox.srt_sysv_path, D-313). A run
	// whose policy has SysvIPC starts it instead of SrtPath; empty refuses
	// such a run.
	SrtSysvPath string
	// NodeDir is the directory of the real node binary (sandbox.node_dir). srt
	// is a node script ("#!/usr/bin/env node"); a mise shim found on PATH makes
	// it fail to start (probe P4). srt is therefore started as
	// <NodeDir>/node <srt script>, whatever the project pins (D-532). Inside
	// the sandbox NodeDir is on PATH after the project's mise toolchain dirs
	// and before the system PATH.
	NodeDir string
	Runner  Runner // nil means the real os/exec runner
	// PassThrough lets an empty SrtPath run argv directly, with the same
	// from-scratch environment and working directory but no OS sandbox.
	// Only for adapters that need no sandbox (scripted) and for tests; the
	// caller must refuse sandbox-requiring adapters (claude) when Sandboxed
	// is false.
	PassThrough bool
	// GoCacheProg is the foreman binary that serves GOCACHEPROG inside the
	// sandbox (D-178); "" means the running binary (SelfExe).
	GoCacheProg string
	// KillGrace is how long a cancelled command's process group, and the
	// strays swept after it, get between SIGTERM and SIGKILL (D-325); zero
	// means DefaultKillGrace.
	KillGrace time.Duration
	// Clock times KillGrace and the cleanup polling; nil means the real clock.
	Clock clock.Clock
	// Shm is the SysV shared memory table the cleanup sweeps; nil means the
	// kernel's (RealShm).
	Shm ShmTable
	// Sem is the SysV semaphore table the cleanup sweeps (D-447); nil means the
	// kernel's (RealSem).
	Sem reap.SemTable
	// CloneDir clones a directory tree by copy-on-write (clonefile); nil means
	// the platform's. It never copies bytes: an error means npm ci runs (D-554).
	CloneDir func(src, dst string) error
	// Listening lists the TCP ports listening on this machine, asked at every
	// start of a local_bind sandbox (nil: netstat); KnownPorts adds the ports
	// of configured live services, up or not (D-650).
	Listening  func(context.Context) ([]int, error)
	KnownPorts func() ([]int, error)
}

// Sandboxed reports whether argv would run inside srt.
func (l Launcher) Sandboxed() bool { return l.SrtPath != "" }

// Command returns the srt argv (without the srt path itself) for argv.
func Command(settingsPath string, argv []string) []string {
	out := []string{"--settings", settingsPath, "--"}
	return append(out, argv...)
}

// Start writes the settings file (0600) into the run tmp and starts argv
// inside the sandbox with exactly the policy environment, in the session repo.
func (l Launcher) Start(ctx context.Context, pol policy.Policy, argv []string, io IO) (Process, error) {
	spec, err := l.spec(ctx, pol, argv, io)
	if err != nil {
		return nil, err
	}
	if spec.Skip {
		return &skipProc{lease: spec.Lease}, nil
	}
	r := l.Runner
	if r == nil {
		r = ExecRunner{Grace: l.KillGrace, Clock: l.Clock}
	}
	p, err := r.Start(ctx, spec)
	if err != nil {
		spec.Lease.Close()
		return nil, err
	}
	if io.Cleanup != nil {
		io.Cleanup.track(p.Pid())
	}
	if spec.Lease == nil {
		return p, nil
	}
	return &leasedProc{Process: p, lease: spec.Lease}, nil
}

// leasedProc holds the warm cache lease until the process has been waited for.
type leasedProc struct {
	Process
	lease *Lease
}

func (p *leasedProc) Wait() (Exit, error) {
	defer p.lease.Close()
	return p.Process.Wait()
}

// spec resolves argv, policy and streams into the process to start.
func (l Launcher) spec(ctx context.Context, pol policy.Policy, argv []string, io IO) (Spec, error) {
	if l.SrtPath == "" && !l.PassThrough {
		return Spec{}, errors.New("launch: srt path not set")
	}
	if len(argv) == 0 || argv[0] == "" {
		return Spec{}, errors.New("launch: empty argv")
	}
	if l.SrtPath != "" {
		var err error
		// D-532: after the toolchain dirs, before the system PATH.
		if pol, err = pol.WithNodeDir(l.NodeDir); err != nil {
			return Spec{}, err
		}
	}
	deny, err := l.denyLivePorts(ctx, pol)
	if err != nil {
		return Spec{}, err
	}
	lease, pol := l.leaseWarm(pol, io.NoGoCache)
	ok := false
	defer func() {
		if !ok {
			lease.Close()
		}
	}()
	pol, uvEnv := l.uvEnv(ctx, pol, lease, io) // D-592: may add a read dir, so before the settings
	settings, err := pol.SettingsJSON()
	if err != nil {
		return Spec{}, err
	}
	if err := os.MkdirAll(pol.RunTmp(), 0o700); err != nil {
		return Spec{}, err
	}
	if err := os.MkdirAll(pol.Tmp(), 0o700); err != nil {
		return Spec{}, err
	}
	if err := os.MkdirAll(pol.Home(), 0o700); err != nil {
		return Spec{}, err
	}
	prepareCaches(pol, lease, io.NoGoCache)
	linked := linkNode(pol.SessionRepo(), lease)
	if err := writePrivate(pol.SettingsPath(), settings); err != nil {
		return Spec{}, err
	}
	// D-082: the generated session gitconfig, rewritten on every start.
	if err := writePrivate(pol.GitConfigPath(), pol.GitConfig()); err != nil {
		return Spec{}, err
	}
	// D-735: the preload NODE_OPTIONS names, and the command's own parallelism
	// lowered to the same share.
	if err := writePrivate(pol.NodeCapPath(), []byte(suite.NodeCap)); err != nil {
		return Spec{}, err
	}
	base := pol.Env()
	argv = suite.Cap(argv, base)
	base = append(base, uvEnv...) // reserved: an ExtraEnv entry of these names is refused
	if lease != nil {
		base = append(base, nodemods.VersionEnv+"="+lease.Dir) // D-673
	}
	env, err := mergeEnv(base, io.ExtraEnv)
	if err != nil {
		return Spec{}, err
	}
	cloned := l.cloneNpm(pol.SessionRepo(), lease, argv, io, env)
	path, args := l.SrtPath, Command(pol.SettingsPath(), argv)
	if pol.SysvIPC() && path != "" {
		if l.SrtSysvPath == "" {
			return Spec{}, errors.New("launch: access.sysv_ipc is set but sandbox.srt_sysv_path is not (D-313)")
		}
		path = l.SrtSysvPath
	}
	if path != "" && l.NodeDir != "" {
		// D-532: srt is a node script; run it on node_dir's node by absolute
		// path, not through PATH, so the project's own node cannot start it.
		path, args = filepath.Join(l.NodeDir, "node"), append(append(deny, path), args...)
	}
	if path == "" {
		path, args = argv[0], argv[1:]
	}
	if io.Nice {
		path, args = NicePath, append([]string{"-n", "10", path}, args...)
	}
	dir, err := workDir(pol.SessionRepo(), io.Dir)
	if err != nil {
		return Spec{}, err
	}
	ok = true
	return Spec{Path: path, Args: args, Env: env, Dir: dir, Stdin: io.Stdin, Stdout: io.Stdout, Stderr: io.Stderr, Lease: lease, Skip: cloned || io.SkipIfLinked && nodemods.Redundant(io.Dir, argv, linked)}, nil
}

// Run starts argv and waits for it to finish.
func (l Launcher) Run(ctx context.Context, pol policy.Policy, argv []string, io IO) (Exit, error) {
	p, err := l.Start(ctx, pol, argv, io)
	if err != nil {
		return Exit{Code: -1}, err
	}
	return p.Wait()
}

// Resolve returns a copy of l with SrtPath and NodeDir replaced by their real
// paths (EvalSymlinks); a missing one is an error naming it (D-081 ②, the
// startup self-check). A pass-through launcher (no SrtPath) is returned as is.
func (l Launcher) Resolve() (Launcher, error) {
	if l.SrtPath == "" {
		return l, nil
	}
	for name, p := range map[string]*string{"srt path": &l.SrtPath, "srt sysv path": &l.SrtSysvPath, "node dir": &l.NodeDir} {
		if *p == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(*p)
		if err != nil {
			return l, fmt.Errorf("launch: %s %s: %w", name, *p, err)
		}
		*p = real
	}
	return l, nil
}

// mergeEnv appends the sorted additions to base, refusing names base sets.
func mergeEnv(base []string, extra map[string]string) ([]string, error) {
	if len(extra) == 0 {
		return base, nil
	}
	have := map[string]bool{}
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		have[name] = true
	}
	names := make([]string, 0, len(extra))
	for n := range extra {
		if n == "" || strings.Contains(n, "=") || have[n] {
			return nil, fmt.Errorf("launch: environment addition %q is invalid or overrides the policy environment", n)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	out := append([]string{}, base...)
	for _, n := range names {
		out = append(out, n+"="+extra[n])
	}
	return out, nil
}

func writePrivate(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ExecRunner runs processes with os/exec. cmd.Env is always set explicitly,
// so the parent environment is never inherited.
type ExecRunner struct {
	// Grace is the time between SIGTERM and SIGKILL for a cancelled process
	// group (D-325); zero means DefaultKillGrace.
	Grace time.Duration
	// Clock times Grace; nil means the real clock.
	Clock clock.Clock
}

// DefaultKillGrace is the default SIGTERM-to-SIGKILL grace period (D-325):
// long enough for embedded Postgres to shut down and free its shared memory.
const DefaultKillGrace = 10 * time.Second

type execProc struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
}

func (r ExecRunner) grace() time.Duration {
	if r.Grace > 0 {
		return r.Grace
	}
	return DefaultKillGrace
}

// Start implements Runner.
func (r ExecRunner) Start(ctx context.Context, s Spec) (Process, error) {
	cmd := exec.CommandContext(ctx, s.Path, s.Args...)
	cmd.Env = append([]string{}, s.Env...)
	if len(cmd.Env) == 0 {
		cmd.Env = []string{} // non-nil: empty, not inherited
	}
	cmd.Dir = s.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.Stdin, s.Stdout, s.Stderr
	// D-091, D-325, D-442: the process leads its own session (and so its own
	// group, pgid == pid) and a cancelled context (a
	// timeout) ends the whole group, not just srt: SIGTERM first so children
	// such as Postgres shut down cleanly, SIGKILL when the grace has passed.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	p := &execProc{cmd: cmd, done: make(chan struct{})}
	clk := r.Clock
	if clk == nil {
		clk = clock.Real()
	}
	cmd.Cancel = func() error {
		timer := clk.NewTimer(r.grace()) // created before the signal, so a fake clock sees it
		go func() {
			defer timer.Stop()
			select {
			case <-p.done:
				if syscall.Kill(-cmd.Process.Pid, 0) != nil {
					return // the whole group is gone
				}
				<-timer.C() // the leader left, members did not
			case <-timer.C():
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}()
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
			return cmd.Process.Signal(syscall.SIGTERM)
		}
		return nil
	}
	// WaitDelay is only the real-time backstop for a descendant that escaped
	// the group and keeps the output pipes open.
	cmd.WaitDelay = r.grace() + 5*time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return p, nil
}

func killGroup(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

func (p *execProc) Pid() int { return p.cmd.Process.Pid }

func (p *execProc) Kill() error { return killGroup(p.cmd) }

func (p *execProc) Wait() (Exit, error) {
	err := p.cmd.Wait()
	p.once.Do(func() { close(p.done) })
	// D-367: exit 0, only a descendant still holds the pipes: end it, keep the result.
	if errors.Is(err, exec.ErrWaitDelay) {
		_ = killGroup(p.cmd)
		err = nil
	}
	if errors.As(err, new(*exec.ExitError)) {
		return waited(p.cmd, err), nil
	}
	return waited(p.cmd, err), err
}
