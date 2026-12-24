package cpubudget

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// pkgStat is the last successful go test of one package.
type pkgStat struct {
	WallSec float64
	CPUSec  float64
}

type recordedTime struct{ Wall, CPU time.Duration }

func (b *Budget) statsPath() string { return filepath.Join(b.Dir, "stats.json") }

func readStats(p string) map[string]pkgStat {
	m := map[string]pkgStat{}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

// recorded returns the last wall and CPU time of a package, if known.
func (b *Budget) recorded(pkg string) (recordedTime, bool) {
	s, ok := readStats(b.statsPath())[path.Clean(pkg)]
	return recordedTime{time.Duration(s.WallSec * float64(time.Second)), time.Duration(s.CPUSec * float64(time.Second))}, ok
}

// record stores the times of a package; best effort, never fails a run.
func (b *Budget) record(pkg string, wall, cpu time.Duration) {
	if os.MkdirAll(b.Dir, 0o700) != nil {
		return
	}
	lock, err := os.OpenFile(filepath.Join(b.Dir, "stats.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX) != nil {
		return
	}
	m := readStats(b.statsPath())
	m[path.Clean(pkg)] = pkgStat{wall.Seconds(), cpu.Seconds()}
	raw, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := b.statsPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, b.statsPath())
	}
}
