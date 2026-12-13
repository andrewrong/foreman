// Package supervise runs the keeper's child processes: each in its own process
// group, recorded in run/pid.json so a restarted keeper adopts what still
// runs, restarted with a backoff (spec/design/keeper.yaml supervise, D-136).
package supervise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PidFileName is the record under <service dir>/run.
const PidFileName = "pid.json"

// PidFile is the content of pid.json: the process and when it started, so a
// recycled pid is told apart from the service.
type PidFile struct {
	Pid       int    `json:"pid"`
	StartTime string `json:"start_time"`
}

// Spec is what the supervisor needs to run one service.
type Spec struct {
	Name   string
	Dir    string // service directory: current/, run/, logs/
	Run    []string
	Env    map[string]string
	Health string // optional; an answering URL means somebody else runs it
	LogMax int64
	// External marks a no-repo service (D-357): it runs in Dir itself, there is
	// no current/ to wait for.
	External bool
	// RestartUnhealthy restarts a running service whose Health has failed for
	// this long, at most MaxHealthRestarts an hour; zero turns it off.
	RestartUnhealthy time.Duration
}

// Current is the directory the service runs in.
func (s Spec) Current() string {
	if s.External {
		return s.Dir
	}
	return filepath.Join(s.Dir, "current")
}

func (s Spec) runDir() string { return filepath.Join(s.Dir, "run") }

// LogPath is the service's log file.
func (s Spec) LogPath() string { return filepath.Join(s.Dir, "logs", s.Name+".log") }

// StoppedMarker exists while the owner has stopped the service: it is neither
// restarted nor deployed automatically.
func (s Spec) StoppedMarker() string { return filepath.Join(s.runDir(), "stopped") }

// OwnerStopped reports the marker.
func (s Spec) OwnerStopped() bool {
	_, err := os.Stat(s.StoppedMarker())
	return err == nil
}

// PsEnv overrides the ps binary when set, for a host or sandbox where the
// system one cannot be used.
const PsEnv = "KEEPER_PS"

// lstartLayout is how ps prints a start time (LC_ALL=C), in the zone of its TZ.
const lstartLayout = "Mon Jan _2 15:04:05 2006"

// ProcInfo reports the start time and zombie state of pid; ok is false when
// ps told nothing: no such process, or ps could not be run (PidFile.Probe tells
// the two apart). The start is RFC3339 in UTC, so it does not depend on the TZ
// or locale of the caller (D-418).
func ProcInfo(pid int) (start string, zombie, ok bool) {
	raw, zombie, ok := psStart(pid, "TZ=UTC")
	if !ok {
		return "", false, false
	}
	t, err := time.ParseInLocation(lstartLayout, raw, time.UTC)
	if err != nil {
		return raw, zombie, true
	}
	return t.Format(time.RFC3339), zombie, true
}

// psStart is ps's own start-time text for pid. tz is the TZ entry ps runs
// with; empty means no TZ at all, so ps uses the system zone.
func psStart(pid int, tz string) (start string, zombie, ok bool) {
	ps := os.Getenv(PsEnv)
	if ps == "" {
		ps = "/bin/ps"
		if _, err := os.Stat(ps); err != nil {
			ps = "/usr/bin/ps"
		}
	}
	cmd := exec.Command(ps, "-o", "lstart=,stat=", "-p", strconv.Itoa(pid))
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TZ=") && !strings.HasPrefix(e, "LC_ALL=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	if tz != "" {
		cmd.Env = append(cmd.Env, tz)
	}
	out, err := cmd.Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 {
		return "", false, false
	}
	return strings.Join(f[:len(f)-1], " "), strings.HasPrefix(f[len(f)-1], "Z"), true
}

// sameStart reports whether recorded names the start time ps reported as
// start (RFC3339 UTC). A record from before D-418 is ps text in the zone the
// keeper ran in, which is the system zone or the TZ it was started with; both
// are tried, whatever TZ the caller has.
func sameStart(pid int, start, recorded string) bool {
	if start == recorded {
		return true
	}
	if recorded == "" {
		return false
	}
	if _, err := time.Parse(time.RFC3339, recorded); err == nil {
		return false
	}
	if t, err := time.ParseInLocation(lstartLayout, recorded, time.UTC); err == nil && t.Format(time.RFC3339) == start {
		return true // the keeper ran with TZ=UTC
	}
	local, _, ok := psStart(pid, "")
	return ok && local == recorded
}

// Liveness is what can be told about a recorded process.
type Liveness int

const (
	Dead Liveness = iota // gone, a zombie, or the pid now belongs to another
	Live
	// Unknown: ps cannot be run (a sandbox refuses it) or no start time was
	// recorded. Such a process is neither started again nor signalled (D-369).
	Unknown
)

// Probe tells whether p is still the process it was written for.
func (p PidFile) Probe() Liveness {
	start, zombie, ok := ProcInfo(p.Pid)
	switch {
	case ok && !zombie && sameStart(p.Pid, start, p.StartTime):
		return Live
	case ok && !zombie && p.StartTime == "":
		return Unknown
	case ok || errors.Is(syscall.Kill(p.Pid, 0), syscall.ESRCH):
		return Dead
	}
	return Unknown
}

// ReadPid reads dir/run/pid.json; ok is false when it does not exist.
func ReadPid(dir string) (p PidFile, ok bool, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "run", PidFileName))
	if errors.Is(err, os.ErrNotExist) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Pid <= 0 {
		return PidFile{}, false, fmt.Errorf("supervise: bad %s in %s", PidFileName, dir)
	}
	return p, true, nil
}

func writePid(dir string, p PidFile) error {
	rd := filepath.Join(dir, "run")
	if err := os.MkdirAll(rd, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(p)
	tmp := filepath.Join(rd, PidFileName+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(rd, PidFileName))
}

// healthClient probes loopback health URLs: no proxy, no redirects followed,
// two seconds per probe.
func healthClient() *http.Client {
	return &http.Client{
		Timeout:       2 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Healthy reports whether url answers with a 2xx within two seconds. Only
// 127.0.0.1 and localhost are probed (services.toml refuses others).
func Healthy(ctx context.Context, rawURL string) bool {
	code, ok := probe(ctx, rawURL)
	return ok && code >= 200 && code < 300
}

// Answers reports whether anything answers url with an HTTP response of any
// status: a listener is there even when the service says it is unhealthy.
func Answers(ctx context.Context, rawURL string) bool {
	_, ok := probe(ctx, rawURL)
	return ok
}

func probe(ctx context.Context, rawURL string) (code int, ok bool) {
	u, err := neturl.Parse(rawURL)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, false
	}
	resp, err := healthClient().Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, true
}

// RotateFile copies path to path.1 and truncates it once it is over max bytes.
// Copy-then-truncate keeps working for a child that holds the file open in
// append mode.
func RotateFile(path string, max int64) error {
	fi, err := os.Stat(path)
	if err != nil || max <= 0 || fi.Size() <= max {
		return nil
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path+".1", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return os.Truncate(path, 0)
}

func killGroup(pid int, sig syscall.Signal) {
	if err := syscall.Kill(-pid, sig); err != nil {
		_ = syscall.Kill(pid, sig)
	}
}
