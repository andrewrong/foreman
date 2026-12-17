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
	"path/filepath"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/procid"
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

// SetStopped writes the owner's stop marker, or with on false removes it.
func (s Spec) SetStopped(on bool) error {
	if !on {
		if err := os.Remove(s.StoppedMarker()); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(s.runDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.StoppedMarker(), nil, 0o600)
}

// OwnerStopped reports the marker.
func (s Spec) OwnerStopped() bool {
	_, err := os.Stat(s.StoppedMarker())
	return err == nil
}

// PsEnv overrides the ps binary when set, for a host or sandbox where the
// system one cannot be used.
const PsEnv = "KEEPER_PS"

// ProcInfo reports the start time and zombie state of pid; ok is false when
// ps told nothing: no such process, or ps could not be run (PidFile.Probe tells
// the two apart). The start does not depend on the caller's TZ (D-418).
func ProcInfo(pid int) (start string, zombie, ok bool) {
	return procid.Info(os.Getenv(PsEnv), pid)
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
	case ok && !zombie && procid.Same(os.Getenv(PsEnv), p.Pid, start, p.StartTime):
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

// Probe is what one health probe saw: the HTTP status when something answered,
// otherwise Err says why nothing did. OK is the Kubernetes httpGet rule.
type Probe struct {
	OK   bool
	Code int
	Err  string
}

// Healthy reports whether url answers with a status in 200..399 within two
// seconds (the Kubernetes httpGet rule; a redirect is healthy and is never
// followed, D-487). Only 127.0.0.1 and localhost are probed (services.toml
// refuses others).
func Healthy(ctx context.Context, rawURL string) bool { return Check(ctx, rawURL).OK }

// Check is Healthy with what it saw (D-501): the keeper's health history bar
// keeps the code or the error of every check. It is the same one probe.
func Check(ctx context.Context, rawURL string) Probe {
	code, ok, why := probe(ctx, rawURL)
	return Probe{OK: ok && code >= 200 && code < 400, Code: code, Err: why}
}

// Answers reports whether anything answers url with an HTTP response of any
// status: a listener is there even when the service says it is unhealthy.
func Answers(ctx context.Context, rawURL string) bool {
	_, ok, _ := probe(ctx, rawURL)
	return ok
}

func probe(ctx context.Context, rawURL string) (code int, ok bool, why string) {
	u, err := neturl.Parse(rawURL)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return 0, false, "not a loopback http URL"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, false, "bad request"
	}
	resp, err := healthClient().Do(req)
	if err != nil {
		var ue *neturl.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is in the service's own record already
		}
		return 0, false, err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, true, ""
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
