package shorttmp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Everything foreman and its tests create directly under the tmp root has a
// name of one of the kinds below, and each kind has a bound: a directory whose
// newest mtime is older than the bound and that the caller does not know to be
// live is a leftover of a process that died, and Sweep removes it (D-569).
// Names that match no kind (gocache, gotmp, cargo-target, rrkeep, the health
// TMPDIRs fm-hl-*) are never touched.

// Kind classifies a directory name under the tmp root.
type Kind int

const (
	KindUnknown     Kind = iota
	KindRun              // fm-<run id>-<tag>, D-102
	KindWarmScratch      // fws-<tag>-<random>, the warm-up scratch
	KindLangWarm         // fw-<digits>, the language warm-up's run dir
	KindWindow           // fw-<8 hex>, a window's TMPDIR
	KindCheckout         // foreman-checkout-<digits>, the rehearsal checkout
	KindTest             // <prefix><digits>, os.MkdirTemp of a test
)

// HealthRunID is the run id of the health checks' persistent TMPDIRs, which
// outlive any run and are pruned by their owner.
const HealthRunID = "hl"

// MaxAge is how old (newest mtime) a directory that is not a Run's may get
// before it is a leftover. It is twice the longest session a role may run
// (config caps role.<name>.timeout at 24h).
const MaxAge = 48 * time.Hour

// RunGrace is how long a Run's directory that foreman's run state does not list
// as live is still kept: a process of another home (a test) may be about to
// record its Run.
const RunGrace = time.Hour

const sessionBound = MaxAge

type rule struct {
	kind   Kind
	re     *regexp.Regexp
	maxAge time.Duration
}

func kinds() []rule {
	return []rule{
		{KindRun, regexp.MustCompile(`^fm-(.+)-([0-9a-f]{6})$`), sessionBound},
		{KindWarmScratch, regexp.MustCompile(`^fws-[0-9a-f]{6}-.+$`), sessionBound},
		{KindLangWarm, regexp.MustCompile(`^fw-[0-9]+$`), sessionBound},
		{KindWindow, regexp.MustCompile(`^fw-[0-9a-f]{8}$`), sessionBound},
		{KindCheckout, regexp.MustCompile(`^foreman-checkout-[0-9]+$`), sessionBound},
		{KindTest, regexp.MustCompile(`^(?:f[a-z0-9]{1,7}?|bpr)[0-9]{7,}$`), sessionBound},
	}
}

// Entry is one directory the sweep considers.
type Entry struct {
	Name  string
	Kind  Kind
	RunID string // KindRun
	Tag   string // KindRun
	Age   time.Duration
}

// Verdict is the caller's say about an Entry.
type Verdict int

const (
	Undecided Verdict = iota // reap when older than the kind's bound
	Keep                     // a live owner: never removed
	Reap                     // removed whatever its age
)

// Classify returns the kind of name and, for a Run's directory, its parts.
func Classify(name string) (Kind, string, string) {
	for _, k := range kinds() {
		m := k.re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if k.kind == KindRun {
			return k.kind, m[1], m[2]
		}
		return k.kind, "", ""
	}
	return KindUnknown, "", ""
}

func maxAge(k Kind) time.Duration {
	for _, c := range kinds() {
		if c.kind == k {
			return c.maxAge
		}
	}
	return 0
}

// Sweep removes the leftovers under root (see above) and returns their names.
// judge, if set, may keep a live owner's directory or reap one at once. Only
// real directories owned by this user are touched, links never followed. A
// missing root is not an error; the first removal error is returned after the
// rest were tried.
func Sweep(root string, now time.Time, judge func(Entry) Verdict) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []string
	var first error
	for _, e := range ents {
		kind, id, tag := Classify(e.Name())
		if kind == KindUnknown || (kind == KindRun && id == HealthRunID) {
			continue
		}
		p := filepath.Join(root, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		en := Entry{Name: e.Name(), Kind: kind, RunID: id, Tag: tag, Age: now.Sub(newest(p, fi))}
		v := Undecided
		if judge != nil {
			v = judge(en)
		}
		if v == Keep || (v == Undecided && en.Age < maxAge(kind)) {
			continue
		}
		if err := removeTree(p); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		removed = append(removed, e.Name())
	}
	return removed, first
}

// newest is the latest mtime of the directory and of its direct children.
func newest(p string, fi os.FileInfo) time.Time {
	t := fi.ModTime()
	es, _ := os.ReadDir(p)
	for _, e := range es {
		if ci, err := e.Info(); err == nil && ci.ModTime().After(t) {
			t = ci.ModTime()
		}
	}
	return t
}

// removeTree is os.RemoveAll that, when it fails, restores owner access on the
// directories below (a Go module cache is read-only) and tries again.
func removeTree(p string) error {
	if err := os.RemoveAll(p); err == nil {
		return nil
	}
	_ = filepath.WalkDir(p, func(q string, d os.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(q, 0o700)
		}
		return nil
	})
	return os.RemoveAll(p)
}

// Gauge reads the file system of the tmp root.
type Gauge struct{ Root string }

// FreePercent is the share of the file system that is free, 0-100; ok is false
// without a root or when it cannot be read.
func (g Gauge) FreePercent() (pct int, ok bool) {
	var st unix.Statfs_t
	if g.Root == "" || unix.Statfs(g.Root, &st) != nil || st.Blocks == 0 {
		return 0, false
	}
	return int(uint64(st.Bavail) * 100 / uint64(st.Blocks)), true
}

// CacheBytes is the size of the shared Go build cache directory under the root
// (0 when there is none). Nothing here cleans it.
func (g Gauge) CacheBytes() int64 {
	if g.Root == "" {
		return 0
	}
	var n int64
	_ = filepath.WalkDir(filepath.Join(g.Root, "gocache"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// WindowName is the name of a window's TMPDIR under the tmp root (D-374).
func WindowName(home, id string) string {
	sum := sha256.Sum256([]byte(home + "\x00" + id))
	return fmt.Sprintf("fw-%x", sum[:4])
}

// WindowNames are the TMPDIR names of the windows registered under home.
func WindowNames(home string) map[string]bool {
	out := map[string]bool{}
	ents, _ := os.ReadDir(filepath.Join(home, "windows"))
	for _, e := range ents {
		if e.IsDir() {
			out[WindowName(home, e.Name())] = true
		}
	}
	return out
}
