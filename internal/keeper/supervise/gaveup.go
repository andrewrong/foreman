package supervise

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// GaveUpFileName is the record under <service dir>/run that exists while the
// keeper has given up restarting a crashing service (D-479). It is on disk so
// that a keeper restart does not start the service again.
const GaveUpFileName = "gave-up.json"

// GaveUp is why and since when the keeper stopped restarting a service.
type GaveUp struct {
	Since  time.Time `json:"since"`
	Detail string    `json:"detail"`
}

func gaveUpPath(dir string) string { return filepath.Join(dir, "run", GaveUpFileName) }

// ReadGaveUp reports the give-up of the service in dir.
func ReadGaveUp(dir string) (g GaveUp, ok bool) {
	raw, err := os.ReadFile(gaveUpPath(dir))
	return g, err == nil && json.Unmarshal(raw, &g) == nil
}

func writeGaveUp(dir string, g GaveUp) error {
	raw, _ := json.Marshal(g)
	if err := os.MkdirAll(filepath.Dir(gaveUpPath(dir)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(gaveUpPath(dir), raw, 0o600)
}

// Ran reports that the service in dir was started at some time (it has a pid
// record): the keeper restarts such a service when it crashes (D-479).
func (s Spec) Ran() bool {
	_, ok, _ := ReadPid(s.Dir)
	return ok
}

// exitDetail is how the last run ended: the exit code when known and the last
// line the service wrote to its log.
func exitDetail(spec Spec, code int, known bool) string {
	var parts []string
	if known {
		parts = append(parts, fmt.Sprintf("退出码 %d", code))
	}
	if line := lastLine(spec.LogPath()); line != "" {
		parts = append(parts, "日志末行："+line)
	}
	if len(parts) == 0 {
		return "没有留下退出码或日志"
	}
	return strings.Join(parts, "，")
}

// lastLine is the last non-empty line within the final 4 KiB of path.
func lastLine(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	buf := make([]byte, min(fi.Size(), 4096))
	if _, err := f.ReadAt(buf, fi.Size()-int64(len(buf))); err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\r\n \t"), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
