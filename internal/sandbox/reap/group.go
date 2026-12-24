package reap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
)

// L0GroupFile is the record of the process group of a running L0 command in the
// Run directory (D-600). The command leads its own session, so pgid == pid.
const L0GroupFile = "l0-group.json"

// RecordGroup writes runDir/L0GroupFile for the process group led by pid, with the
// start time that tells a recycled pid apart. It is written atomically.
func RecordGroup(runDir string, pid int) error {
	start, _, _ := ProcInfo(pid)
	raw, err := json.Marshal(PidFile{Pid: pid, StartTime: start})
	if err != nil {
		return err
	}
	path := filepath.Join(runDir, L0GroupFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ClearGroup removes the record, but only when it still names pid: a newer check
// of the same Run that replaced it keeps its own.
func ClearGroup(runDir string, pid int) {
	if pf, ok := readGroup(runDir); ok && pf.Pid != pid {
		return
	}
	_ = os.Remove(filepath.Join(runDir, L0GroupFile))
}

// KillRecordedGroup ends the process group an earlier check of the Run left
// recorded, when that process is still the one recorded, and removes the record.
// It reports whether a live group was signalled. An unreadable record is dropped.
func KillRecordedGroup(runDir string) bool {
	pf, ok := readGroup(runDir)
	if !ok {
		_ = os.Remove(filepath.Join(runDir, L0GroupFile))
		return false
	}
	defer os.Remove(filepath.Join(runDir, L0GroupFile))
	if !pf.Alive() {
		return false
	}
	return syscall.Kill(-pf.Pid, syscall.SIGKILL) == nil
}

func readGroup(runDir string) (PidFile, bool) {
	raw, err := os.ReadFile(filepath.Join(runDir, L0GroupFile))
	if err != nil {
		return PidFile{}, false
	}
	var pf PidFile
	if json.Unmarshal(raw, &pf) != nil || pf.Pid <= 1 {
		return PidFile{}, false
	}
	return pf, true
}
