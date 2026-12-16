package checks

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const (
	// window is the span error lines are counted over, and spikeMin and
	// spikeRatio what a window needs: this many lines and this many times the
	// average window of the last day (history windows).
	window     = 10 * time.Minute
	spikeMin   = 20
	spikeRatio = 3.0
	history    = 144
	// spikeWarm is how many finished windows (one hour) a service needs before
	// a window can be a spike: against less there is no average to judge by.
	spikeWarm = 6

	// dockerTail is the --tail of a docker logs ask; --since bounds it, and
	// the reply is cut to MaxRead anyway.
	dockerTail = 100000
)

// logs reads what the service logged since the last pass and runs the two
// checkers that live on it: error_spike (matching lines per window) and quiet
// (no output for quiet_after). A host or external service's log file is read
// from where the last pass stopped; a docker service's output since the last
// good ask comes from `docker compose logs --since`, which has second
// resolution, so a line of the boundary second can be counted twice.
func (p *pass) logs(ctx context.Context, s *services.Service, running bool) {
	lg := &p.st.Log
	spike := s.Check.Enabled(services.CheckErrorSpike)
	quiet := s.Check.Enabled(services.CheckQuiet) && s.Check.QuietAfter > 0
	if s.IsInstall() || !spike && !quiet {
		p.drop(services.CheckErrorSpike)
		p.drop(services.CheckQuiet)
		*lg = supervise.LogScan{}
		return
	}
	docker := s.Way == "docker"
	if docker && !running {
		p.drop(services.CheckQuiet)
		lg.LastOutput = time.Time{}
		return
	}
	first := !lg.Started
	lg.Started = true
	if lg.WindowStart.IsZero() {
		lg.WindowStart = p.now
	}
	var text []byte
	var grew bool
	if docker {
		text, grew = p.dockerText(ctx, s, first)
	} else {
		text, grew = p.fileText(s, first)
	}
	if spike {
		for line := range bytes.Lines(text) {
			if s.Check.CountsAsError(line) {
				lg.Count++
			}
		}
		if p.now.Sub(lg.WindowStart) >= window {
			p.closeWindow(s.Name)
		}
	} else {
		p.drop(services.CheckErrorSpike)
		lg.Count, lg.History = 0, nil
	}
	p.quiet(s, running, quiet, grew)
}

// closeWindow judges the window that just ended and starts the next.
func (p *pass) closeWindow(name string) {
	lg := &p.st.Log
	sum := 0
	for _, n := range lg.History {
		sum += n
	}
	avg := 0.0
	if len(lg.History) > 0 {
		avg = float64(sum) / float64(len(lg.History))
	}
	switch n := lg.Count; {
	case n >= spikeMin && len(lg.History) >= spikeWarm && float64(n) >= spikeRatio*avg:
		p.open(services.CheckErrorSpike, fmt.Sprintf("最近 10 分钟匹配 %d 行错误日志", n),
			fmt.Sprintf("服务 %s 日志中的错误激增：最近 10 分钟匹配 %d 行，过去 24 小时每 10 分钟平均 %.1f 行", name, n, avg))
	case n < spikeMin:
		p.clear(services.CheckErrorSpike, fmt.Sprintf("服务 %s 日志中的错误已恢复正常：最近 10 分钟匹配 %d 行", name, n))
	}
	lg.History = append(lg.History, lg.Count)
	if len(lg.History) > history {
		lg.History = lg.History[len(lg.History)-history:]
	}
	lg.Count, lg.WindowStart = 0, p.now
}

// quiet opens the problem when a running service has printed nothing for
// longer than quiet_after, and clears it when it prints again.
func (p *pass) quiet(s *services.Service, running, on, grew bool) {
	lg := &p.st.Log
	switch {
	case !running:
		p.drop(services.CheckQuiet)
		lg.LastOutput = time.Time{}
	case !on:
		p.drop(services.CheckQuiet)
	case grew:
		lg.LastOutput = p.now
		p.clear(services.CheckQuiet, fmt.Sprintf("服务 %s 又有日志输出了", s.Name))
	case lg.LastOutput.IsZero():
		lg.LastOutput = p.now
	case p.now.Sub(lg.LastOutput) > s.Check.QuietAfter:
		p.open(services.CheckQuiet, fmt.Sprintf("已超过 %s 没有新的日志输出", s.Check.QuietAfter),
			fmt.Sprintf("服务 %s 已超过 %s 没有新的日志输出", s.Name, s.Check.QuietAfter))
	}
}

// dockerText is what the containers logged since the last good ask. The first
// look only marks the time: what was logged before is not counted.
func (p *pass) dockerText(ctx context.Context, s *services.Service, first bool) (text []byte, grew bool) {
	lg := &p.st.Log
	if first {
		lg.Since = p.now
		return nil, false
	}
	out, err := p.c.Docker.Logs(ctx, s, dockerTail, lg.Since)
	if err != nil {
		return nil, false
	}
	lg.Since = p.now
	return tail([]byte(out), p.c.maxRead()), out != ""
}

// fileText is what was appended to the service's log file since the last pass.
// A file that is smaller than the offset or has another inode (truncated or
// rotated) is read from its start, a half line waits for its newline, and at
// most MaxRead bytes are read: of more, the last ones.
func (p *pass) fileText(s *services.Service, first bool) (text []byte, grew bool) {
	lg := &p.st.Log
	path := supervise.Spec{Name: s.Name, Dir: s.Dir}.LogPath()
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false
	}
	var ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = st.Ino
	}
	size := fi.Size()
	switch {
	case first:
		lg.Ino, lg.Offset = ino, size
		return nil, false
	case ino != lg.Ino || size < lg.Offset:
		lg.Ino, lg.Offset = ino, 0
	}
	if size == lg.Offset {
		return nil, false
	}
	start, limit := lg.Offset, int64(p.c.maxRead())
	if size-start > limit {
		start = size - limit
	}
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return nil, false
	}
	if start > lg.Offset {
		buf = dropFirstLine(buf) // the cut fell somewhere in a line
	}
	whole := buf[:bytes.LastIndexByte(buf, '\n')+1]
	lg.Offset = size - int64(len(buf)-len(whole)) // a half line at the end is for the next pass
	return whole, true
}

// tail is the last max bytes of b without the line they begin in the middle
// of; b itself when it is not longer.
func tail(b []byte, max int) []byte {
	if len(b) <= max {
		return b
	}
	return dropFirstLine(b[len(b)-max:])
}

// dropFirstLine is b after its first newline; nothing when it has none.
func dropFirstLine(b []byte) []byte {
	_, rest, _ := bytes.Cut(b, []byte("\n"))
	return rest
}

func (c *Checker) maxRead() int {
	if c.MaxRead > 0 {
		return c.MaxRead
	}
	return defaultMaxRead
}
