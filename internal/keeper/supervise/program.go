package supervise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// ProgramFileName is the record of the program an external service was
// started from, under <service dir>/run (D-475).
const ProgramFileName = "program.json"

// Program is the executable a start resolved: Lookup is the absolute path
// before symlinks (what a package manager replaces), Path where it led, and
// Size and Mtime what was on disk then.
type Program struct {
	Lookup string    `json:"lookup"`
	Path   string    `json:"path"`
	Size   int64     `json:"size"`
	Mtime  time.Time `json:"mtime"`
}

// identify resolves lookup and reads what is on disk now.
func identify(lookup string) (Program, bool) {
	path, err := filepath.EvalSymlinks(lookup)
	if err != nil {
		return Program{}, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return Program{}, false
	}
	return Program{Lookup: lookup, Path: path, Size: fi.Size(), Mtime: fi.ModTime()}, true
}

func (p Program) same(q Program) bool {
	return p.Path == q.Path && p.Size == q.Size && p.Mtime.Equal(q.Mtime)
}

// recordProgram writes the record for the command path started in cwd; one
// that cannot be resolved leaves no record rather than a stale one.
func recordProgram(dir, cmdPath, cwd string) {
	file := filepath.Join(dir, "run", ProgramFileName)
	if !filepath.IsAbs(cmdPath) {
		cmdPath = filepath.Join(cwd, cmdPath)
	}
	p, ok := identify(cmdPath)
	if !ok {
		_ = os.Remove(file)
		return
	}
	raw, _ := json.Marshal(p)
	tmp := file + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, file)
	}
}

// readProgram is the record in the service dir; ok is false when there is none.
func readProgram(dir string) (rec Program, ok bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "run", ProgramFileName))
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.Lookup == "" {
		return Program{}, false
	}
	return rec, true
}

// ProgramUpdate is the program on disk now for the service in dir; changed is
// true only when the service has a record and the program resolves to another
// file than the one recorded.
func ProgramUpdate(dir string) (now Program, changed bool) {
	rec, ok := readProgram(dir)
	if !ok {
		return Program{}, false
	}
	now, ok = identify(rec.Lookup)
	return now, ok && !now.same(rec)
}

// ID names this very file on disk: the same program never has two IDs, a
// replaced one has another.
func (p Program) ID() string {
	return p.Path + "|" + strconv.FormatInt(p.Size, 10) + "|" + p.Mtime.UTC().Format(time.RFC3339Nano)
}

// ProgramText is the `foreman status` text of the external service in dir, led
// by the "；" that joins it to the status line: the day its program was last
// changed, and, once the program on disk is another than the one the process
// was started from, that the update waits for a restart. "" when the service
// has no record (started by an older keeper).
func ProgramText(dir string) string {
	rec, ok := readProgram(dir)
	if !ok {
		return ""
	}
	text := "；程序 " + rec.Mtime.Local().Format("01-02") + " 更新"
	if now, ok := identify(rec.Lookup); !ok || !now.same(rec) {
		text += "；程序已更新，重启后生效"
	}
	return text
}
