// Package supervise runs the keeper's child processes: each in its own process
// group, recorded in run/pid.json so a restarted keeper adopts what still
// runs, restarted with a backoff (spec/design/keeper.yaml supervise, D-136).
package supervise

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
	// RestartUnhealthy restarts a running service whose Health has failed for
	// this long, at most MaxHealthRestarts an hour; zero turns it off.
	RestartUnhealthy time.Duration
}

// Current is the directory the service runs in.
func (s Spec) Current() string { return filepath.Join(s.Dir, "current") }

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

// ProcInfo reports the start time and zombie state of pid; ok is false when
// the process does not exist. It asks ps, which prints the start time as text
// on both macOS and Linux.
func ProcInfo(pid int) (start string, zombie, ok bool) {
	ps := "/bin/ps"
	if _, err := os.Stat(ps); err != nil {
		ps = "/usr/bin/ps"
	}
	cmd := exec.Command(ps, "-o", "lstart=,stat=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 {
		return "", false, false
	}
	return strings.Join(f[:len(f)-1], " "), strings.HasPrefix(f[len(f)-1], "Z"), true
}

// Alive reports whether p is still the process it was written for.
func (p PidFile) Alive() bool {
	start, zombie, ok := ProcInfo(p.Pid)
	return ok && !zombie && start == p.StartTime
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

// Healthy reports whether url answers with a 2xx within two seconds. It sends
// one HTTP/1.0 GET over a loopback TCP connection and reads the status line:
// only 127.0.0.1 and localhost are probed (services.toml refuses others), so
// this is not an outbound HTTP client in the sense of D-097.
func Healthy(ctx context.Context, rawURL string) bool {
	u, err := neturl.Parse(rawURL)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return false
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return false
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.0\r\nHost: %s\r\nConnection: close\r\n\r\n", u.RequestURI(), u.Host); err != nil {
		return false
	}
	status, err := bufio.NewReader(conn).ReadString('\n')
	f := strings.Fields(status)
	return err == nil && len(f) >= 2 && strings.HasPrefix(f[0], "HTTP/") && strings.HasPrefix(f[1], "2")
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
