package checks_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

const (
	mib = int64(1) << 20
	gib = int64(1) << 30
)

// dataFile gives the service's data directory a sparse file of the given
// logical size, so a test can "grow" a data directory without writing bytes.
func (r *rig) dataFile(name, file string, size int64) {
	r.t.Helper()
	p := filepath.Join(r.svc(name).Check.DataDir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
}

// test:check-disk-growth-hour-and-day (D-480): the data directory is measured
// once an hour; it alerts when it grew more than 1 GiB since the last
// measurement or more than 5 GiB within 24 hours, once per episode, with one
// notice when the growth stops.
func TestCheckDiskGrowthHourAndDay(t *testing.T) {
	t.Parallel()
	t.Run("one hour", func(t *testing.T) {
		r := newRig(t, ext)
		r.dataFile("ext", "db", mib)
		r.tick() // first measurement: 1 MiB
		r.dataFile("ext", "db", 3*gib)
		r.ticks(59)
		r.expect() // measured at most hourly: not yet
		r.tick()
		r.expect("服务 ext 的数据目录一小时内增长 3.0 GiB（超过 1 GiB）")
		if got, want := supervise.CheckText(r.svc("ext").Dir), "；检查问题：数据目录一小时内增长 3.0 GiB"+r.sinceText(); got != want {
			t.Fatalf("status text %q, want %q", got, want)
		}
		r.ticks(60)
		r.expect("服务 ext 的数据目录增长已恢复正常")
	})
	t.Run("one day", func(t *testing.T) {
		r := newRig(t, ext)
		r.dataFile("ext", "db", 0)
		r.tick()
		size := int64(0)
		for h := 1; h <= 7; h++ {
			size += 900 * mib // under 1 GiB in each hour
			r.dataFile("ext", "db", size)
			r.ticks(60)
			switch h {
			case 6:
				r.expect("服务 ext 的数据目录 24 小时内增长 5.3 GiB（超过 5 GiB）")
			default:
				r.expect() // h=5 is 4.4 GiB; h=7 is the same episode
			}
		}
	})
}

// test:check-disk-too-large-notice-once (D-480): a data directory with more
// entries than the walk budget is not measured; the owner hears that once,
// not at every hourly try; a directory that does not exist is not an error.
func TestCheckDiskTooLargeNoticeOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.maxEntries = 5
	r.restart()
	r.ticks(120)
	r.expect() // no data directory
	for i := range 10 {
		r.dataFile("ext", "f"+strconv.Itoa(i), mib)
	}
	r.ticks(180)
	r.expect("服务 ext 的数据目录条目过多（超过 5 个），无法测量，磁盘增长检查已跳过")
	for i := range 10 {
		if err := os.Remove(filepath.Join(r.svc("ext").Check.DataDir, "f"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	r.ticks(180)
	r.expect()
}

// test:check-volume-free-low (D-480): when less than 10% of the volume that
// holds the service home is free the owner hears once, and once more when it
// is back above 12%; a restarted keeper does not repeat the first notice.
func TestCheckVolumeFreeLow(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.tick()
	r.expect()
	r.freePct = 9
	r.tick()
	r.expect("keeper 所在磁盘剩余空间仅 9%（低于 10%），请清理")
	r.restart()
	r.freePct = 8
	r.ticks(3)
	r.expect() // same episode, even for a keeper that just started
	r.freePct = 11
	r.tick()
	r.expect() // not yet 12%
	r.freePct = 13
	r.tick()
	r.expect("keeper 所在磁盘剩余空间已恢复到 13%")
	r.tick()
	r.expect()
}
