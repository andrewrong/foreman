package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/sandbox/reap"
)

// FlagRunSession selects the launcher mode of the foreman binary: foremand
// starts "<exe> -foreman-run-session <run dir> -- <argv...>" in a new session
// (setsid); the launcher records pid.json and then execs argv, so the session
// process keeps the launcher's pid (state-machine.yaml reconciler, GEM-6).
const FlagRunSession = "-foreman-run-session"

// PidFileName is written by the launcher into the run directory.
const PidFileName = reap.PidFileName

// handshakeFD is the descriptor the launcher closes once pid.json is on disk;
// foremand blocks on its read end instead of polling for the file.
const handshakeFD = 3

// PidFile and its reader live in reap, which needs them to find a run's session.
type PidFile = reap.PidFile

// ReadPidFile reads runDir/pid.json; ok is false when it does not exist.
func ReadPidFile(runDir string) (PidFile, bool, error) { return reap.ReadPidFile(runDir) }

// ProcInfo reads a process's start time and state (see reap.ProcInfo).
func ProcInfo(pid int) (start string, zombie, ok bool) { return reap.ProcInfo(pid) }

// KillRun terminates a Run's session (see reap.KillRun).
func KillRun(runDir string) ([]int, error) {
	short, _ := ShortTmpPath(filepath.Base(runDir), runDir) // none if it cannot be named
	return reap.KillRun(runDir, short)
}

// Handle is a session started by StartDetached. Done closes when the process
// exited and was reaped; it exists so tests can wait for a real exit without
// sleeping, and so a daemon never leaves a zombie.
type Handle struct {
	Pid  int
	done chan struct{}
	exit Exit

	timedOut atomic.Bool
}

// TimedOut reports whether the launcher killed the session for exceeding
// Detached.Timeout. Valid after Done is closed.
func (h *Handle) TimedOut() bool { return h.timedOut.Load() }

// Done is closed when the process has exited.
func (h *Handle) Done() <-chan struct{} { return h.done }

// Exit is valid after Done is closed.
func (h *Handle) Exit() Exit { return h.exit }

// Detached carries what a detached session needs besides the policy.
type Detached struct {
	RunDir string
	// Exe is the foreman binary that serves FlagRunSession; default SelfExe().
	Exe        string
	Stdin      []byte
	ExtraEnv   map[string]string
	StdoutPath string
	StderrPath string
	// NoGoCache: see IO.NoGoCache.
	NoGoCache bool
	// Timeout is the hard session limit (D-091): when it passes, the whole
	// process group (and any leftover with TMPDIR in the run dir, KillRun) is
	// killed, whether or not the scheduler ticks. Zero means none. The timer
	// lives in the foremand process; after a restart the scheduler's own
	// deadline check is the only enforcement.
	Timeout time.Duration
	// Clock times Timeout and the CPU watchdog; nil means the real clock.
	Clock clock.Clock
	// Limits are the resource limits of the session tree (D-443).
	Limits Limits
}

// StartDetached starts argv through a launcher in its own session so that it
// outlives foremand. It returns after the launcher wrote pid.json (a pipe
// handshake, not polling). The caller creates launch.lock before and records
// the pid in the Run after.
func (l Launcher) StartDetached(pol policy.Policy, argv []string, d Detached) (*Handle, error) {
	spec, err := l.spec(context.Background(), pol, argv, IO{ExtraEnv: d.ExtraEnv, NoGoCache: d.NoGoCache})
	if err != nil {
		return nil, err
	}
	// D-178: the session inherits the lease descriptor (fd 4, not close-on-exec),
	// so the warm version stays pinned while any process of the session lives,
	// across a foremand restart; foremand's own copy is dropped after the start.
	defer spec.Lease.Close()
	exe := d.Exe
	if exe == "" {
		if exe, err = SelfExe(); err != nil {
			return nil, err
		}
	}
	stdin, err := os.CreateTemp(d.RunDir, "stdin-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(stdin.Name())
	defer stdin.Close()
	if _, err := io.Copy(stdin, bytes.NewReader(d.Stdin)); err != nil {
		return nil, err
	}
	if _, err := stdin.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	out, err := os.Create(d.StdoutPath)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	errf, err := os.Create(d.StderrPath)
	if err != nil {
		return nil, err
	}
	defer errf.Close()
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer pr.Close()

	cmd := exec.Command(exe, append([]string{FlagRunSession, d.RunDir, "--", spec.Path}, spec.Args...)...)
	cmd.Env = append([]string{}, spec.Env...)
	if d.Limits.Nice > 0 {
		cmd.Env = append(cmd.Env, envNice+"="+strconv.Itoa(d.Limits.Nice))
	}
	cmd.Dir = spec.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, errf
	cmd.ExtraFiles = []*os.File{pw}
	if spec.Lease != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, spec.Lease.File())
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return nil, err
	}
	_ = pw.Close()
	h := &Handle{Pid: cmd.Process.Pid, done: make(chan struct{})}
	if d.Timeout > 0 {
		clk := d.Clock
		if clk == nil {
			clk = clock.Real()
		}
		timer := clk.NewTimer(d.Timeout) // created here so a fake clock sees it before any Advance
		go func() {
			defer timer.Stop()
			select {
			case <-h.done:
			case <-timer.C():
				select {
				case <-h.done: // ended just before the deadline
				default:
					h.timedOut.Store(true)
					_, _ = KillRun(d.RunDir)
				}
			}
		}()
	}
	go func() {
		err := cmd.Wait()
		h.exit = waited(cmd, err)
		close(h.done)
	}()
	d.Limits.startWatch(d.Clock, d.RunDir, h.Pid, h.done)
	_, _ = io.Copy(io.Discard, pr) // EOF: the launcher closed the handshake or died
	pf, ok, err := ReadPidFile(d.RunDir)
	if err != nil || !ok || pf.Pid != h.Pid {
		return nil, fmt.Errorf("launch: launcher did not record pid.json (err %v)", err)
	}
	return h, nil
}

// waited is the Exit of a command whose Wait returned err.
func waited(cmd *exec.Cmd, err error) Exit {
	x := exitOf(err)
	if s := cmd.ProcessState; s != nil {
		x.CPU = s.UserTime() + s.SystemTime()
	}
	return x
}

func exitOf(err error) Exit {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		return Exit{Code: code, Signaled: code < 0}
	}
	if err != nil {
		return Exit{Code: -1}
	}
	return Exit{}
}

// MaybeRunSession serves FlagRunSession and the GOCACHEPROG helper
// (policy.FlagGoCacheProg) and never returns in those modes;
// otherwise it returns immediately. Call it first in main and in TestMain.
func MaybeRunSession() {
	maybeRunGoCacheProg()
	if len(os.Args) < 5 || os.Args[1] != FlagRunSession || os.Args[3] != "--" {
		return
	}
	fmt.Fprintln(os.Stderr, "launcher:", runSession(os.Args[2], os.Args[4:]))
	os.Exit(125)
}

// runSession writes pid.json, releases the handshake and execs argv. It
// returns only on failure.
func runSession(runDir string, argv []string) error {
	pid := os.Getpid()
	start, _, ok := ProcInfo(pid)
	if !ok {
		return fmt.Errorf("cannot read own start time of %d", pid)
	}
	raw, _ := json.Marshal(PidFile{Pid: pid, StartTime: start})
	tmp := filepath.Join(runDir, PidFileName+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(runDir, PidFileName)); err != nil {
		return err
	}
	_ = syscall.Close(handshakeFD) // the session must not inherit it
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	if err := applyNice(); err != nil {
		return err
	}
	return syscall.Exec(path, argv, os.Environ())
}

// SelfExe is the absolute path of the running foreman binary. os.Args[0] is
// not enough: keeper starts foremand as ./bin/foreman, and a relative path is
// resolved against the child's working directory, not the parent's.
func SelfExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("launch: own binary: %w", err)
	}
	return exe, nil
}
