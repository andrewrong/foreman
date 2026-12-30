// Package cpubudget keeps local test runs from starving the owner's machine
// (D-604). Runners ask for slots; a slot is a flock on a file in a directory
// shared by every window, so the kernel frees it when the holder dies. The
// number of slots on offer is computed from the machine: cores, minus a reserve
// for the owner, minus the load that is not ours. Requests that do not fit wait
// in a FIFO queue; light runs need no slot.
package cpubudget

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/load"
	"golang.org/x/sys/unix"

	"github.com/andrewrong/foreman/internal/clock"
)

// Poll is how often a waiting request looks at the slots again.
const Poll = 2 * time.Second

// MaxWait is how long a request waits for the slots it asked for before it
// settles for Config.MediumSlots.
const MaxWait = 10 * time.Minute

// A waiting request says so once, again every noticeEvery, and says when it got
// its slots if it had waited longer than slowWait.
const (
	noticeEvery = 10 * time.Minute
	slowWait    = 30 * time.Second
)

// Config holds the tunable numbers; the zero Config means DefaultConfig.
type Config struct {
	Reserve     int           // cores kept for the owner
	Floor       int           // the budget never drops below this
	MediumSlots int           // slots of a medium run
	HeavySlots  int           // slots of a heavy run
	LightProcs  int           // GOMAXPROCS of a light run (it holds no slot)
	MaxWait     time.Duration // wait before a larger request settles for MediumSlots
	LightWall   time.Duration // recorded time below which a package is light
	HeavyWall   time.Duration // recorded time from which a package is heavy
}

// DefaultConfig returns the defaults.
func DefaultConfig() Config {
	return Config{Reserve: 4, Floor: 2, MediumSlots: 2, HeavySlots: 4, LightProcs: 2,
		MaxWait: MaxWait, LightWall: 10 * time.Second, HeavyWall: 60 * time.Second}
}

// Budget hands out slots. Load and Cores are seams (default: the machine's
// 1-minute load average and core count).
type Budget struct {
	Dir    string
	Clock  clock.Clock
	Load   func() float64
	Cores  func() int
	Config Config
	Notice io.Writer // where a wait is announced; os.Stderr when nil

	seq atomic.Uint64 // makes tickets of one process distinct
}

// Lease is a set of held slots. Children started with the lease's files as
// ExtraFiles keep the slots until they exit.
type Lease struct{ files []*os.File }

// Release closes the launcher's copy of every slot file.
func (l *Lease) Release() {
	for _, f := range l.files {
		f.Close()
	}
	l.files = nil
}

// unlock frees the slots for every process that shares the files, then closes
// them. Use it only once the command that was given the slots has ended.
func (l *Lease) unlock() {
	for _, f := range l.files {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	}
	l.Release()
}

func (b *Budget) cfg() Config {
	if b.Config == (Config{}) {
		return DefaultConfig()
	}
	return b.Config
}

func (b *Budget) cores() int {
	if b.Cores != nil {
		return b.Cores()
	}
	return runtime.NumCPU()
}

func (b *Budget) load() float64 {
	if b.Load != nil {
		return b.Load()
	}
	a, err := load.Avg()
	if err != nil {
		return 0
	}
	return a.Load1
}

// Acquire waits for n slots. n <= 0 is a light run and returns at once. A
// request that has waited MaxWait settles for MediumSlots when it asked for
// more. It returns an error only when ctx ends (the queue place is then freed)
// or the slot directory cannot be used.
func (b *Budget) Acquire(ctx context.Context, n int) (*Lease, error) {
	if n <= 0 {
		return &Lease{}, nil
	}
	cfg := b.cfg()
	qdir := filepath.Join(b.Dir, "queue")
	if err := os.MkdirAll(qdir, 0o700); err != nil {
		return nil, err
	}
	start := b.Clock.Now()
	name := fmt.Sprintf("%020d-%010d-%d", start.UnixNano(), b.seq.Add(1), os.Getpid())
	ticket, err := os.OpenFile(filepath.Join(qdir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer func() { ticket.Close(); os.Remove(ticket.Name()) }()
	if err := unix.Flock(int(ticket.Fd()), unix.LOCK_EX); err != nil {
		return nil, err
	}
	var told time.Time // when the wait was last announced
	for {
		// A request above the most the machine can ever grant would never be
		// satisfiable, so it gets the ceiling instead of waiting out MaxWait.
		want := min(n, max(cfg.Floor, b.cores()-cfg.Reserve))
		if want > cfg.MediumSlots && b.Clock.Now().Sub(start) >= cfg.MaxWait {
			want = cfg.MediumSlots
		}
		ahead, held := waiting(qdir, name), 0
		if ahead == 0 {
			files, busy, ok := b.take(want, cfg)
			if ok {
				if waited := b.Clock.Now().Sub(start); waited > slowWait {
					b.notice("foreman cpu: 拿到 %d 个 CPU 槽，共等了 %s", want, waited.Round(time.Second))
				}
				return &Lease{files: files}, nil
			}
			held = busy
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if now := b.Clock.Now(); told.IsZero() || now.Sub(told) >= noticeEvery {
			b.announce(want, ahead, held, now.Sub(start), told.IsZero(), cfg)
			told = now
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-b.Clock.After(Poll):
		}
	}
}

// announce says what a waiting request is waiting for.
func (b *Budget) announce(want, ahead, held int, waited time.Duration, first bool, cfg Config) {
	why := fmt.Sprintf("本机已占用 %d 个槽或外部负载过高", held)
	if ahead > 0 {
		why = fmt.Sprintf("前面还有 %d 个请求", ahead)
	}
	if !first {
		b.notice("foreman cpu: 仍在等待 CPU 槽：需要 %d 个，%s，已等 %s", want, why, waited.Round(time.Second))
		return
	}
	settle := ""
	if want > cfg.MediumSlots {
		settle = fmt.Sprintf("；等满 %d 分钟后降为 %d 个", int(cfg.MaxWait/time.Minute), cfg.MediumSlots)
	}
	b.notice("foreman cpu: 等待 CPU 槽：需要 %d 个，%s%s", want, why, settle)
}

func (b *Budget) notice(format string, args ...any) {
	w := b.Notice
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, format+"\n", args...)
}

// waiting counts the live tickets ahead of name (0: name is at the head);
// tickets whose owner died (their lock is free) are removed on the way.
func waiting(qdir, name string) (ahead int) {
	ents, err := os.ReadDir(qdir)
	if err != nil {
		return 0
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names {
		if n >= name {
			break
		}
		p := filepath.Join(qdir, n)
		f, err := os.OpenFile(p, os.O_RDWR, 0o600)
		if err != nil {
			continue
		}
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil {
			os.Remove(p) // stale
			f.Close()
			continue
		}
		f.Close()
		ahead++
	}
	return ahead
}

// take tries once to lock want slot files within the current budget; held is
// the number of slots others hold.
func (b *Budget) take(want int, cfg Config) (files []*os.File, held int, ok bool) {
	cores := b.cores()
	nfiles := max(cores, cfg.Floor, want)
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return nil, 0, false
	}
	var free []*os.File
	for i := 0; i < nfiles; i++ {
		f, err := os.OpenFile(filepath.Join(b.Dir, fmt.Sprintf("slot-%d", i)), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			continue
		}
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			held++
			f.Close()
			continue
		}
		free = append(free, f)
	}
	foreign := max(0, b.load()-float64(held))
	capacity := max(cfg.Floor, int(float64(cores-cfg.Reserve)-foreign))
	if held+want > capacity || len(free) < want {
		for _, f := range free {
			f.Close()
		}
		return nil, held, false
	}
	for _, f := range free[want:] {
		f.Close()
	}
	return free[:want], held, true
}
