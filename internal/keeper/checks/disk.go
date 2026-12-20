package checks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const (
	gib = float64(1 << 30)

	// diskEvery is the least time between two measurements of a data
	// directory; growth is judged against the one before (when it is at most
	// twice that old) for the hour and against the oldest of the last day.
	diskEvery   = time.Hour
	diskDay     = 24 * time.Hour
	growthHour  = 1 * (1 << 30)
	growthDay   = 5 * (1 << 30)
	keyVolume   = "volume_free"
	volumeLow   = 10.0 // percent free below which the owner is told
	volumeAgain = 12.0 // and above which it is over
)

var errTooMany = errors.New("too many entries")

// disk measures the service's data directory at most hourly with a bounded
// walk and opens the problem when it grew more than 1 GiB since the last
// measurement or more than 5 GiB within 24 hours. Under the service directory
// the deploy artefacts (releases, current, run) are not counted. A directory
// the walk cannot finish within MaxEntries entries is not measured; that is
// kept for the status line and the owner is not told. A directory that does
// not exist is skipped.
func (p *pass) disk(s *services.Service) {
	ds := &p.st.Disk
	if !s.Check.Enabled(services.CheckDiskGrowth) {
		p.drop(services.CheckDiskGrowth)
		*ds = supervise.DiskScan{}
		return
	}
	if !ds.Tried.IsZero() && p.now.Sub(ds.Tried) < diskEvery {
		return
	}
	if _, err := os.Stat(s.Check.DataDir); err != nil {
		return
	}
	ds.Tried = p.now
	limit := p.c.MaxEntries
	if limit <= 0 {
		limit = defaultMaxEntries
	}
	size, ok := dirSize(s.Check.DataDir, deployDirs(s.Dir), limit, p.c.FileBytes)
	if !ok {
		ds.TooLarge = true
		return
	}
	ds.TooLarge = false
	kept := ds.Samples[:0]
	for _, smp := range ds.Samples {
		if p.now.Sub(smp.At) <= diskDay {
			kept = append(kept, smp)
		}
	}
	var hour, day int64
	if n := len(kept); n > 0 {
		day = size - kept[0].Bytes
		if p.now.Sub(kept[n-1].At) <= 2*diskEvery {
			hour = size - kept[n-1].Bytes
		}
	}
	ds.Samples = append(kept, supervise.DiskSample{At: p.now, Bytes: size})
	switch {
	case hour > growthHour:
		p.growth(s.Name, "一小时内", "1 GiB", hour)
	case day > growthDay:
		p.growth(s.Name, " 24 小时内", "5 GiB", day)
	default:
		p.clear(services.CheckDiskGrowth, fmt.Sprintf("服务 %s 的数据目录增长已恢复正常", s.Name))
	}
}

// growth opens the disk_growth problem: over is the bytes grown within span.
func (p *pass) growth(name, span, limit string, over int64) {
	p.open(services.CheckDiskGrowth, fmt.Sprintf("数据目录%s增长 %.1f GiB", span, float64(over)/gib),
		fmt.Sprintf("服务 %s 的数据目录%s增长 %.1f GiB（超过 %s）", name, span, float64(over)/gib, limit))
}

// deployDirs are what the keeper puts in a service directory: not growth of
// the service's own data.
func deployDirs(dir string) []string {
	return []string{filepath.Join(dir, "releases"), filepath.Join(dir, "current"), filepath.Join(dir, "run")}
}

// dirSize is the sum of the sizes of the files under root, leaving out the
// paths in skip, each as fileBytes counts it (nil: its own size); false when
// the walk would pass limit entries. What vanishes during the walk is skipped.
func dirSize(root string, skip []string, limit int, fileBytes func(fs.FileInfo) int64) (int64, bool) {
	var total int64
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if slices.Contains(skip, path) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil // SkipDir on a file would skip its siblings too
		}
		if n++; n > limit {
			return errTooMany
		}
		if !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				if fileBytes != nil {
					total += fileBytes(fi)
				} else {
					total += fi.Size()
				}
			}
		}
		return nil
	})
	return total, !errors.Is(err, errTooMany)
}

// volume tells the owner when less than volumeLow percent of the volume that
// holds the keeper home is free, and when it is back above volumeAgain; the
// record is the keeper home's own.
func (c *Checker) volume(now time.Time) {
	free, total, err := c.free(c.Home)
	if err != nil || total == 0 {
		return
	}
	pct := float64(free) * 100 / float64(total)
	st := supervise.ReadChecks(c.Home)
	p := &pass{c: c, st: &st, now: now}
	_, was := st.Problems[keyVolume]
	switch {
	case pct < volumeLow:
		p.open(keyVolume, fmt.Sprintf("磁盘剩余空间仅 %.0f%%", pct),
			fmt.Sprintf("keeper 所在磁盘剩余空间仅 %.0f%%（低于 %.0f%%），请清理", pct, volumeLow))
	case pct >= volumeAgain:
		p.clear(keyVolume, fmt.Sprintf("keeper 所在磁盘剩余空间已恢复到 %.0f%%", pct))
	}
	if _, is := st.Problems[keyVolume]; is != was {
		supervise.WriteChecks(c.Home, st)
	}
}

func (c *Checker) free(path string) (free, total uint64, err error) {
	if c.Free != nil {
		return c.Free(path)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}
