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

// Backoff constants of the restart rule: up to FreeRestarts exits within
// Window restart at once; further ones wait FirstDelay, doubling to MaxDelay.
const (
	FreeRestarts = 5
	Window       = 10 * time.Minute
	FirstDelay   = 5 * time.Minute
	MaxDelay     = 60 * time.Minute
	// ExitBusy is the exit code of a new version that found its predecessor
	// still running: its first run does not count.
	ExitBusy = 75
	// StopGrace is how long Stop waits after SIGTERM before SIGKILL.
	StopGrace = 30 * time.Second
	stopPoll  = 100 * time.Millisecond
	// MaxHealthRestarts is the cap of restarts for failing health per hour.
	MaxHealthRestarts = 2
)

// Backoff is the restart bookkeeping of one service.
type Backoff struct {
	exits []time.Time
	next  time.Time
}

// Exited records an exit at now and returns whether the owner must be told
// (the backoff has started or grown). free exits do not count.
func (b *Backoff) Exited(now time.Time, free bool) (notify bool) {
	if free {
		return false
	}
	kept := b.exits[:0]
	for _, t := range b.exits {
		if now.Sub(t) < Window {
			kept = append(kept, t)
		}
	}
	b.exits = append(kept, now)
	over := len(b.exits) - FreeRestarts
	if over <= 0 {
		b.next = time.Time{}
		return false
	}
	d := FirstDelay
	for i := 1; i < over && d < MaxDelay; i++ {
		d *= 2
	}
	b.next = now.Add(min(d, MaxDelay))
	return true
}

// Ready reports whether a restart may happen at now.
func (b *Backoff) Ready(now time.Time) bool { return !now.Before(b.next) }

// Next is the earliest restart time (zero when none is held back).
func (b *Backoff) Next() time.Time { return b.next }

type proc struct {
	spec    Spec
	pid     PidFile
	cmd     *exec.Cmd
	done    chan struct{} // closed when a started child is reaped; nil if adopted
	code    int
	fresh   bool // first run of a new version
	counted bool // the exit was handled
	bo      Backoff
	// failingSince is when the health check began to fail without a pass in
	// between; healthRestarts are the times of restarts caused by it.
	failingSince   time.Time
	healthRestarts []time.Time
	// started is when the process was launched; startFailed is set while the
	// last attempt to launch it failed; badSince is when the outage the keeper
	// publishes (state.json, D-326) began.
	started     time.Time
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
// first run of a newly deployed version (exit 75 is then free).
func (s *Supervisor) Start(spec Spec, fresh bool) error {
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
	p := &proc{spec: spec, pid: pf, cmd: cmd, done: make(chan struct{}), fresh: fresh, started: s.Clock.Now()}
	s.mu.Lock()
	if old := s.procs[spec.Name]; old != nil {
		p.bo, p.badSince = old.bo, old.badSince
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
// it, its backoff holds it back, or its health URL already answers (a process
// somebody else, such as crew during migration, still runs).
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
	if p.pid.Pid != 0 && !p.counted {
		s.noteExit(p, spec, now)
	}
	if !p.bo.Ready(now) {
		return
	}
	if spec.Health != "" && Healthy(ctx, spec.Health) {
		return
	}
	if err := s.Start(spec, false); err != nil {
		s.mu.Lock()
		p.startFailed = true
		s.mu.Unlock()
		s.notify(fmt.Sprintf("服务 %s 启动失败：%v", spec.Name, err))
	}
}

func (s *Supervisor) noteExit(p *proc, spec Spec, now time.Time) {
	s.mu.Lock()
	free := p.fresh && p.code == ExitBusy
	p.counted = true
	notify := p.bo.Exited(now, free)
	next := p.bo.Next()
	s.mu.Unlock()
	if notify {
		s.notify(fmt.Sprintf("服务 %s 反复退出，下次重启推迟到 %s", spec.Name, next.Format("15:04")))
	}
}

// NextRestart is when name may be started again (zero: now).
func (s *Supervisor) NextRestart(name string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.procs[name]; p != nil {
		return p.bo.Next()
	}
	return time.Time{}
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
	if err := s.Start(spec, false); err != nil {
		s.notify(fmt.Sprintf("服务 %s 重启失败：%v", spec.Name, err))
		return
	}
	s.mu.Lock()
	s.procs[spec.Name].healthRestarts = restarts
	s.mu.Unlock()
}
