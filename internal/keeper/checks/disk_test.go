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

// dataScale is how many bytes the Checker counts for each byte of a data
// file (Checker.FileBytes): a test "grows" a data directory by gigabytes with
// files of a few megabytes, as the RAM disk the gate runs on is small and does
// not keep sparse files sparse.
const dataScale = 1024

// dataFile gives the service's data directory a file that the Checker counts
// as size bytes.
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
	if err := f.Truncate(size / dataScale); err != nil {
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
// entries than the walk budget is not measured; the owner is not notified, the
// status line says so for as long as it holds, and it is gone once the
// directory can be measured again.
func TestCheckDiskTooLargeNoticeOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	r.maxEntries = 5
	r.restart()
	dir := r.svc("ext").Dir
	for i := range 10 {
		r.dataFile("ext", "f"+strconv.Itoa(i), mib)
	}
	r.ticks(180)
	r.expect()
	if got, want := supervise.CheckText(dir), "；数据目录条目过多，无法测量磁盘增长"; got != want {
		t.Fatalf("status text %q, want %q", got, want)
	}
	for i := range 10 {
		if err := os.Remove(filepath.Join(dir, "f"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	r.ticks(180)
	r.expect()
	if got := supervise.CheckText(dir); got != "" {
		t.Fatalf("status text %q after the directory shrank", got)
	}
}

// test:check-disk-default-dir-skips-deploy-artefacts (D-480): the default data
// directory is the whole service directory, without releases/, current and
// run/, which are deploy artefacts and not growth of the service's data; a
// data_dir that does not exist is skipped without a word.
func TestCheckDiskDefaultDirSkipsDeployArtefacts(t *testing.T) {
	t.Parallel()
	r := newRig(t, ext)
	dir := r.svc("ext").Dir
	r.dataFile("ext", "seed", mib)
	r.tick()
	for _, f := range []string{"releases/20261201/bin", "current", "run/big"} {
		r.dataFile("ext", f, 3*gib)
	}
	r.ticks(120)
	r.expect()
	r.dataFile("ext", "library/books", 3*gib)
	r.ticks(60)
	r.expect("服务 ext 的数据目录一小时内增长 3.0 GiB（超过 1 GiB）")
	if dir != r.svc("ext").Check.DataDir {
		t.Fatalf("default data dir %q, want the service directory %q", r.svc("ext").Check.DataDir, dir)
	}

	r = newRig(t, extWith(`data_dir = "nope"`))
	r.ticks(180)
	r.expect()
	if got := supervise.CheckText(r.svc("ext").Dir); got != "" {
		t.Fatalf("a missing data dir shows %q", got)
	}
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
