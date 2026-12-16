package supervise

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// Restart rule (D-479): a service that exits is started again at once, at most
// MaxRestarts times within Window; the exit after that makes the keeper give
// up and leave it stopped until the owner starts it.
const (
	MaxRestarts = 3
	Window      = 10 * time.Minute
	// ExitBusy is the exit code of a new version that found its predecessor
	// still running: its first run does not count.
	ExitBusy = 75
	// StopGrace is how long Stop waits after SIGTERM before SIGKILL.
	StopGrace = 30 * time.Second
	stopPoll  = 100 * time.Millisecond
	// MaxHealthRestarts is the cap of restarts for failing health per hour.
	MaxHealthRestarts = 2
)

// Crashes are the exits of one service within Window.
type Crashes struct{ exits []time.Time }

// Exited records an exit at now and reports whether it is more than
// MaxRestarts within Window (the keeper gives up). free exits do not count.
func (c *Crashes) Exited(now time.Time, free bool) (gaveUp bool) {
	if free {
		return false
	}
	kept := c.exits[:0]
	for _, t := range c.exits {
		if now.Sub(t) < Window {
			kept = append(kept, t)
		}
	}
	c.exits = append(kept, now)
	return len(c.exits) > MaxRestarts
}

type proc struct {
	spec    Spec
	pid     PidFile
	cmd     *exec.Cmd
	done    chan struct{} // closed when a started child is reaped; nil if adopted
	code    int
	fresh   bool // first run of a new version
	counted bool // the exit was handled
	crashes Crashes
	// failingSince is when the health check began to fail without a pass in
	// between; healthRestarts are the times of restarts caused by it.
	failingSince   time.Time
	healthRestarts []time.Time
	// startFailed is set while the last attempt to launch it failed; badSince is
	// when the outage the keeper publishes (state.json, D-326) began.
	startFailed bool
	badSince    time.Time
}

// Supervisor runs services as children, each in its own process group.
type Supervisor struct {
	Clock      clock.Clock
	SecretsDir string
	// Notify tells the owner (Chinese text).
	Notify func(string)
	// Pause waits for a process to die between liveness polls; it defaults to
	// waiting on Clock.
	Pause func(time.Duration)

	mu    sync.Mutex
	procs map[string]*proc
}

func (s *Supervisor) pause(d time.Duration) {
	if s.Pause != nil {
		s.Pause(d)
		return
	}
	<-s.Clock.After(d)
}

func (s *Supervisor) notify(msg string) {
	if s.Notify != nil {
		s.Notify(msg)
	}
}

func (s *Supervisor) get(name string) *proc {
	if s.procs == nil {
		s.procs = map[string]*proc{}
	}
	if p := s.procs[name]; p != nil {
		return p
	}
	s.procs[name] = &proc{}
	return s.procs[name]
}

func (p *proc) probe() Liveness {
	if p.pid.Pid == 0 {
		return Dead
	}
	if p.done != nil { // our child: ps is not needed
		select {
		case <-p.done:
			return Dead
		default:
			return Live
		}
	}
	return p.pid.Probe()
}

// alive reports that the process runs or may still run.
func (p *proc) alive() bool { return p.probe() != Dead }

// Adopt takes over the process pid.json names when it runs or may run (keeper
// restart): it is neither killed nor restarted. A keeper that executed itself
// again is still the parent of what it started, so those are waited for, or
// each would stay defunct once it exits (D-369). Only that pid is waited for:
// other commands keep their exit status.
func (s *Supervisor) Adopt(spec Spec) bool {
	pf, ok, err := ReadPid(spec.Dir)
	if err != nil || !ok {
		return false
	}
	var ws syscall.WaitStatus
	reaped, err := syscall.Wait4(pf.Pid, &ws, syscall.WNOHANG, nil)
	child := err == nil && reaped == 0
	if err == nil && !child { // it had already exited
		return false
	}
	if !child && pf.Probe() == Dead {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.get(spec.Name)
	p.spec, p.pid, p.cmd, p.done = spec, pf, nil, nil
	if child {
		p.done = make(chan struct{})
		go s.reap(p, p.done)
	}
	return true
}

// reap waits for an adopted child and closes done.
func (s *Supervisor) reap(p *proc, done chan struct{}) {
	var ws syscall.WaitStatus
	_, err := syscall.Wait4(p.pid.Pid, &ws, 0, nil)
	for errors.Is(err, syscall.EINTR) {
		_, err = syscall.Wait4(p.pid.Pid, &ws, 0, nil)
	}
	s.mu.Lock()
	if err == nil && ws.Exited() {
		p.code = ws.ExitStatus()
	}
	s.mu.Unlock()
	close(done)
}

// Running reports the pid of the live process of name.
func (s *Supervisor) Running(name string) (pid int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.procs[name]
	if p == nil || !p.alive() {
		return 0, false
	}
	return p.pid.Pid, true
}

// Start launches spec in current/ in a new process group. fresh marks the
// first run of a newly deployed version (exit 75 is then free). It is how the
// owner or a deploy starts a service: a give-up (D-479) is cleared and the
// crashes counted so far are forgotten.
func (s *Supervisor) Start(spec Spec, fresh bool) error {
	if err := os.Remove(gaveUpPath(spec.Dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if st, ok := ReadState(spec.Dir); ok && st.Reason == ReasonGaveUp {
		clearState(spec.Dir) // status must not keep saying it until the next poll
	}
	return s.start(spec, fresh, false)
}

// start is Start; keepCrashes carries the crash count over to the new process
// (the keeper's own restarts).
func (s *Supervisor) start(spec Spec, fresh, keepCrashes bool) error {
	if len(spec.Run) == 0 {
		return errors.New("supervise: empty run")
	}
	s.mu.Lock()
	old := s.procs[spec.Name]
	s.mu.Unlock()
	if old != nil && old.probe() == Unknown {
		return fmt.Errorf("supervise: start %s: cannot tell whether pid %d still runs", spec.Name, old.pid.Pid)
	}
	if err := os.MkdirAll(filepath.Dir(spec.LogPath()), 0o700); err != nil {
		return err
	}
	if err := RotateFile(spec.LogPath(), spec.LogMax); err != nil {
		return err
	}
	logf, err := os.OpenFile(spec.LogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(spec.Run[0], spec.Run[1:]...)
	cmd.Dir = spec.Current()
	cmd.Env = append(os.Environ(), "KEEPER_SERVICE="+spec.Name, "KEEPER_SERVICE_DIR="+spec.Dir, "KEEPER_SECRETS="+s.SecretsDir)
	for k, v := range spec.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return fmt.Errorf("supervise: start %s: %w", spec.Name, err)
	}
	start, _, _ := ProcInfo(cmd.Process.Pid)
	pf := PidFile{Pid: cmd.Process.Pid, StartTime: start}
	p := &proc{spec: spec, pid: pf, cmd: cmd, done: make(chan struct{}), fresh: fresh}
	s.mu.Lock()
	if old := s.procs[spec.Name]; old != nil {
		p.badSince = old.badSince
		if keepCrashes {
			p.crashes = old.crashes
		}
	}
	if s.procs == nil {
		s.procs = map[string]*proc{}
	}
	s.procs[spec.Name] = p
	s.mu.Unlock()
	go func() {
		err := cmd.Wait()
		logf.Close()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		s.mu.Lock()
		p.code = code
		s.mu.Unlock()
		close(p.done)
	}()
	if err := writePid(spec.Dir, pf); err != nil {
		return err
	}
	if spec.External {
		recordProgram(spec.Dir, cmd.Path, cmd.Dir) // run/ exists now
	}
	return nil
}

// Stop sends SIGTERM to the whole process group of name, SIGKILL after grace.
// A service that is not running is fine. It returns false, and tells the owner,
// when the process state is unknown: nothing is signalled then.
func (s *Supervisor) Stop(name string, grace time.Duration) bool {
	s.mu.Lock()
	p := s.procs[name]
	s.mu.Unlock()
	if p == nil || !p.alive() {
		return true
	}
	if p.probe() != Unknown {
		killGroup(p.pid.Pid, syscall.SIGTERM)
		if s.waitDead(p, grace) {
			return true
		}
	}
	if p.probe() != Unknown {
		killGroup(p.pid.Pid, syscall.SIGKILL)
		s.waitDead(p, time.Minute)
		return true
	}
	s.notify(fmt.Sprintf("服务 %s 进程状态未知（无法确认 pid %d），没有发信号，它可能仍在运行", name, p.pid.Pid))
	return false
}

func (s *Supervisor) waitDead(p *proc, grace time.Duration) bool {
	if p.done != nil { // our child: its reaping is the signal
		select {
		case <-p.done:
			return true
		case <-s.Clock.After(grace):
			return !p.alive()
		}
	}
	for range int(grace/stopPoll) + 1 { // adopted: only polling tells
		if !p.alive() {
			return true
		}
		s.pause(stopPoll)
	}
	return !p.alive()
}

// Reconcile starts every spec whose process is gone, unless the owner stopped
// it, the keeper gave up on it (D-479), or its health URL already answers (a
// process somebody else, such as crew during migration, still runs).
func (s *Supervisor) Reconcile(ctx context.Context, specs []Spec) {
	now := s.Clock.Now()
	for _, spec := range specs {
		s.mu.Lock()
		p := s.get(spec.Name)
		s.mu.Unlock()
		s.reconcileOne(ctx, p, spec, now)
		s.publish(spec, now)
	}
}

func (s *Supervisor) reconcileOne(ctx context.Context, p *proc, spec Spec, now time.Time) {
	if p.alive() {
		s.watchHealth(ctx, p, spec, now)
		return
	}
	if spec.OwnerStopped() {
		return
	}
	if _, err := os.Stat(spec.Current()); err != nil && !spec.External { // not deployed yet
		return
	}
	if _, gaveUp := ReadGaveUp(spec.Dir); gaveUp {
		return
	}
	if p.pid.Pid != 0 && !p.counted && s.noteExit(p, spec, now) {
		return
	}
	if spec.Health != "" && Healthy(ctx, spec.Health) {
		return
	}
	if err := s.start(spec, false, true); err != nil {
		s.mu.Lock()
		p.startFailed = true
		s.mu.Unlock()
		s.notify(fmt.Sprintf("服务 %s 启动失败：%v", spec.Name, err))
	}
}

// noteExit counts the exit of p and, when it is more than MaxRestarts within
// Window, gives up: the record makes every later reconcile (and keeper) leave
// the service stopped, and the owner is told once (D-479).
func (s *Supervisor) noteExit(p *proc, spec Spec, now time.Time) (gaveUp bool) {
	s.mu.Lock()
	free := p.fresh && p.code == ExitBusy
	p.counted = true
	gaveUp = p.crashes.Exited(now, free)
	code := p.code
	s.mu.Unlock()
	if !gaveUp {
		return false
	}
	detail := exitDetail(spec, code, p.done != nil)
	if err := writeGaveUp(spec.Dir, GaveUp{Since: now, Detail: detail}); err != nil {
		s.notify(fmt.Sprintf("服务 %s 反复崩溃但无法记录放弃重启：%v", spec.Name, err))
		return false
	}
	s.notify(fmt.Sprintf("服务 %s 连续崩溃（%s 内自动重启 %d 次后仍退出），keeper 不再重启它，保持停止；最后一次：%s。排查后用 foreman start %s 启动", spec.Name, Window, MaxRestarts, detail, spec.Name))
	return true
}

// watchHealth restarts a live service whose health URL has been failing for
// spec.RestartUnhealthy, at most MaxHealthRestarts per hour.
func (s *Supervisor) watchHealth(ctx context.Context, p *proc, spec Spec, now time.Time) {
	if spec.Health == "" {
		return
	}
	if Healthy(ctx, spec.Health) {
		p.failingSince = time.Time{}
		return
	}
	if p.failingSince.IsZero() {
		p.failingSince = now
	}
	if spec.RestartUnhealthy <= 0 || p.probe() == Unknown {
		return
	}
	if now.Sub(p.failingSince) < spec.RestartUnhealthy {
		return
	}
	recent := p.healthRestarts[:0]
	for _, t := range p.healthRestarts {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	p.healthRestarts = recent
	if len(recent) >= MaxHealthRestarts {
		return
	}
	s.notify(fmt.Sprintf("服务 %s 健康检查已连续失败 %s，重启", spec.Name, spec.RestartUnhealthy))
	s.Stop(spec.Name, StopGrace)
	restarts := append(recent, now)
	if err := s.start(spec, false, true); err != nil {
		s.notify(fmt.Sprintf("服务 %s 重启失败：%v", spec.Name, err))
		return
	}
	s.mu.Lock()
	s.procs[spec.Name].healthRestarts = restarts
	s.mu.Unlock()
}
