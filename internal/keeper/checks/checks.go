// Package checks is the checker layer of keeper (D-480): health_fail,
// error_spike, disk_growth and quiet for every declared service, and the free
// space of the volume under the keeper home. A checker only tells the owner; it
// never restarts, stops or changes a service. Each problem is an episode: one
// notice when it starts, one when it clears, and its state is kept under
// <service dir>/run so a keeper restart repeats nothing.
package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/healthlog"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const (
	// Every is the least time between two passes over the services.
	Every = time.Minute
	// HealthFailAfter is how many failed health checks in a row are a problem.
	HealthFailAfter = 3

	defaultMaxRead    = 4 << 20
	defaultMaxEntries = 200000
)

// Logs is what the checkers need of a docker service's containers: the way
// that serves `foreman logs` (D-478).
type Logs interface {
	Logs(ctx context.Context, s *services.Service, tail int, since time.Time) (string, error)
}

// Checker runs the checkers over the declared services. Poll is called from
// the keeper loop only.
type Checker struct {
	Clock  clock.Clock
	Home   string // keeper home: the volume check and its record
	Notify func(string)
	Docker Logs

	// Probe checks a health URL; nil is supervise.Check.
	Probe func(ctx context.Context, url string) supervise.Probe
	// Free reports the free and total bytes of the volume holding path; nil is
	// the file system's own answer.
	Free func(path string) (free, total uint64, err error)
	// MaxRead bounds the log bytes read in one pass of one service and
	// MaxEntries the files and directories one data directory walk visits;
	// zero is 4 MiB and 200000.
	MaxRead, MaxEntries int
	// FileBytes is the size counted for a file of the data directory; nil is
	// its own size. A test passes a multiple so that a file of a few KiB
	// stands for gigabytes without needing that space on the volume.
	FileBytes func(fs.FileInfo) int64

	last time.Time
}

// pass is one look at one record: the problems it opens and clears are
// notified here, so every checker follows the same episode rule.
type pass struct {
	c   *Checker
	st  *supervise.CheckState
	now time.Time
	dir string // the service directory whose health history records the episodes (D-493); empty: none
}

// open starts the episode of key; an episode that is already open is not told
// again.
func (p *pass) open(key, detail, notice string) {
	if _, ok := p.st.Problems[key]; ok {
		return
	}
	if p.st.Problems == nil {
		p.st.Problems = map[string]supervise.CheckProblem{}
	}
	p.st.Problems[key] = supervise.CheckProblem{Since: p.now, Detail: detail}
	p.c.Notify(notice)
	p.record(key, healthlog.Bad, detail)
}

// record keeps the episode edge in the service's health history.
func (p *pass) record(key, state, detail string) {
	if p.dir != "" {
		healthlog.Record(p.dir, key, state, detail, p.now)
	}
}

// clear ends the episode of key with a notice; no episode, no notice.
func (p *pass) clear(key, notice string) {
	if _, ok := p.st.Problems[key]; ok {
		delete(p.st.Problems, key)
		p.c.Notify(notice)
		p.record(key, healthlog.OK, "")
	}
}

// drop ends the episode of key silently: its checker is off or no longer
// applies.
func (p *pass) drop(key string) {
	if _, ok := p.st.Problems[key]; ok {
		delete(p.st.Problems, key)
		p.record(key, healthlog.OK, "")
	}
}

// Poll runs one pass over all services, at most once an Every of the clock.
func (c *Checker) Poll(ctx context.Context, all []*services.Service) {
	now := c.Clock.Now()
	if !c.last.IsZero() && now.Sub(c.last) < Every {
		return
	}
	c.last = now
	for _, s := range all {
		c.service(ctx, s, now)
	}
	c.volume(now)
}

// service runs the checkers of s and writes its record when they changed it.
func (c *Checker) service(ctx context.Context, s *services.Service, now time.Time) {
	st := supervise.ReadChecks(s.Dir)
	before, _ := json.Marshal(st)
	p := &pass{c: c, st: &st, now: now, dir: s.Dir}
	run := running(s)
	p.health(ctx, s, run)
	p.logs(ctx, s, run)
	p.disk(s)
	if after, _ := json.Marshal(st); !bytes.Equal(before, after) {
		supervise.WriteChecks(s.Dir, st)
	}
}

// running says the service has a process (host, external) or running
// containers (docker) that the owner did not stop; an install service has
// neither.
func running(s *services.Service) bool {
	if (supervise.Spec{Name: s.Name, Dir: s.Dir}).OwnerStopped() {
		return false
	}
	switch {
	case s.IsInstall():
		return false
	case s.Way == "docker":
		st, ok := supervise.ReadDocker(s.Dir)
		return ok && st.State == supervise.DockerRunning
	}
	pf, ok, err := supervise.ReadPid(s.Dir)
	return err == nil && ok && pf.Probe() == supervise.Live
}

// health counts failed health checks of a running host or external service
// (a docker service's health is the container watch, D-472) and opens the
// problem at HealthFailAfter in a row.
func (p *pass) health(ctx context.Context, s *services.Service, running bool) {
	if s.Health == "" || s.Way == "docker" || s.IsInstall() || !running || !s.Check.Enabled(services.CheckHealthFail) {
		p.st.HealthBad = 0
		p.drop(services.CheckHealthFail)
		return
	}
	probe := p.c.Probe
	if probe == nil {
		probe = supervise.Check
	}
	res := probe(ctx, s.Health)
	healthlog.RecordCheck(s.Dir, healthlog.Check{At: p.now, OK: res.OK, Code: res.Code, Err: res.Err}) // D-501
	if res.OK {
		p.st.HealthBad = 0
		p.clear(services.CheckHealthFail, fmt.Sprintf("服务 %s 的健康检查已恢复", s.Name))
		return
	}
	if p.st.HealthBad < HealthFailAfter {
		p.st.HealthBad++
	}
	if p.st.HealthBad >= HealthFailAfter {
		p.open(services.CheckHealthFail, fmt.Sprintf("健康检查已连续失败 %d 次", HealthFailAfter),
			fmt.Sprintf("服务 %s 健康检查已连续失败 %d 次，请检查服务", s.Name, HealthFailAfter))
	}
}
