package reap

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/procid"
)

// PidFileName is written by the launcher into the run directory.
const PidFileName = "pid.json"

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
		return PidFile{}, false, fmt.Errorf("reap: bad %s in %s", PidFileName, runDir)
	}
	return p, true, nil
}

// Alive reports whether the process of p is still the running session: it
// exists, is not a zombie and started when pid.json says it did.
func (p PidFile) Alive() bool {
	start, zombie, ok := ProcInfo(p.Pid)
	return ok && !zombie && procid.Same("", p.Pid, start, p.StartTime)
}

// SysOutput runs a system tool in the C locale without trusting PATH: a launcher
// runs with the session's minimal PATH, which on macOS does not contain /bin.
func SysOutput(name string, args ...string) ([]byte, error) {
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
	out, _ := SysOutput("ps", "-o", cols, "-p", strconv.Itoa(pid))
	return strings.Fields(string(out))
}

// ProcInfo reads a process's start time (RFC3339 UTC, independent of the
// caller's TZ, D-418) and state with ps (works on macOS and Linux; there is no
// /proc on macOS).
func ProcInfo(pid int) (start string, zombie, ok bool) { return procid.Info("", pid) }

// PidAlive reports whether a process of pid exists (a zombie counts).
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
