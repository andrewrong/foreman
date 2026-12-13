package launch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/procid"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// FlagRunSession selects the launcher mode of the foreman binary: foremand
// starts "<exe> -foreman-run-session <run dir> -- <argv...>" in a new session
// (setsid); the launcher records pid.json and then execs argv, so the session
// process keeps the launcher's pid (state-machine.yaml reconciler, GEM-6).
const FlagRunSession = "-foreman-run-session"

// PidFileName is written by the launcher into the run directory.
const PidFileName = "pid.json"

// handshakeFD is the descriptor the launcher closes once pid.json is on disk;
// foremand blocks on its read end instead of polling for the file.
const handshakeFD = 3

// PidFile is the content of pid.json: the process and when it started, so a
// recycled pid is told apart from the session (reconciler idempotency).
type PidFile struct {
	Pid       int    `json:"pid"`
	StartTime string `json:"start_time"`
}

// ReadPidFile reads runDir/pid.json; ok is false when it does not exist.
func ReadPidFile(runDir string) (p PidFile, ok bool, err error) {
	raw, err := os.ReadFile(filepath.Join(runDir, PidFileName))
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Pid <= 0 {
		return PidFile{}, false, fmt.Errorf("launch: bad %s in %s", PidFileName, runDir)
	}
	return p, true, nil
}

// Alive reports whether the process of p is still the running session: it
// exists, is not a zombie and started when pid.json says it did.
func (p PidFile) Alive() bool {
	start, zombie, ok := ProcInfo(p.Pid)
	return ok && !zombie && procid.Same("", p.Pid, start, p.StartTime)
}

// sysOutput runs a system tool in the C locale without trusting PATH: a launcher
// runs with the session's minimal PATH, which on macOS does not contain /bin.
func sysOutput(name string, args ...string) ([]byte, error) {
	path := name
	for _, p := range []string{"/usr/bin/" + name, "/bin/" + name} {
		if _, err := os.Stat(p); err == nil {
			path = p
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/bin:/usr/bin"}
	return cmd.Output()
}

// psRow is the ps columns of one process as fields, none if there is no such one.
func psRow(pid int, cols string) []string {
	out, _ := sysOutput("ps", "-o", cols, "-p", strconv.Itoa(pid))
	return strings.Fields(string(out))
}

// ProcInfo reads a process's start time (RFC3339 UTC, independent of the
// caller's TZ, D-418) and state with ps (works on macOS and Linux; there is no
// /proc on macOS).
func ProcInfo(pid int) (start string, zombie, ok bool) { return procid.Info("", pid) }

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
	// Clock times Timeout; nil means the real clock.
	Clock clock.Clock
}

// StartDetached starts argv through a launcher in its own session so that it
// outlives foremand. It returns after the launcher wrote pid.json (a pipe
// handshake, not polling). The caller creates launch.lock before and records
// the pid in the Run after.
func (l Launcher) StartDetached(pol policy.Policy, argv []string, d Detached) (*Handle, error) {
	spec, err := l.spec(pol, argv, IO{ExtraEnv: d.ExtraEnv, NoGoCache: d.NoGoCache})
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
		h.exit = exitOf(cmd.Wait())
		close(h.done)
	}()
	_, _ = io.Copy(io.Discard, pr) // EOF: the launcher closed the handshake or died
	pf, ok, err := ReadPidFile(d.RunDir)
	if err != nil || !ok || pf.Pid != h.Pid {
		return nil, fmt.Errorf("launch: launcher did not record pid.json (err %v)", err)
	}
	return h, nil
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
