package revision

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// adopt records disk (the config directory as scanDisk read it) as a new
// revision unless it equals the latest one, and returns the revision in force.
// It is how a hand edit of a config file becomes a revision (D-022, D-161):
// the same table, diff and snapshot as Save, actor owner.
func (s *Store) adopt(ctx context.Context, disk map[string]string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rev int64
	var raw string
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT rev, snapshot FROM config_revisions ORDER BY rev DESC LIMIT 1`).Scan(&rev, &raw)
	})
	var before map[string]string
	switch {
	case errors.Is(err, sql.ErrNoRows):
		before = map[string]string{}
	case err != nil:
		return 0, err
	default:
		if err := json.Unmarshal([]byte(raw), &before); err != nil {
			return 0, fmt.Errorf("revision: corrupt latest snapshot: %w", err)
		}
		if len(changedNames(before, disk)) == 0 {
			return rev, nil
		}
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		rev, err = insertRev(tx, diffFiles(before, disk), Owner, s.now(), disk)
		return err
	})
	return rev, err
}

func hashFiles(files map[string]string) string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%d:%s%d:%s", len(n), n, len(files[n]), files[n])
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Reloader lets a running foremand follow edits of the config files (D-161).
// Tick, called once per scheduler tick, notices a changed file by content,
// loads the directory through the normal schema validation and, when valid,
// records it as a revision and makes it the configuration in force; an
// invalid edit is rejected, the previous configuration stays and the owner is
// told. Keys that foremand cannot apply while it runs are listed by status.
type Reloader struct {
	store  *Store
	notify func(string)
	logf   func(format string, args ...any)

	mu       sync.Mutex
	baked    *schema.Effective // what foremand started with
	cur      *schema.Effective // in force
	rev      int64
	seen     string // hash of the files last examined
	rejected string // why the last edit was refused; empty when the files in force are the files on disk
	failed   string // why valid files could not be recorded as a revision (retried each tick)
	restart  []string
}

// NewReloader starts following the config directory of s. baked is the
// configuration foremand loaded at start; the directory is recorded as a
// revision when it differs from the latest one (so the revision shown is that
// of the running configuration). notify takes owner-facing text; nil drops it.
func NewReloader(ctx context.Context, s *Store, baked *schema.Effective, notify func(string)) (*Reloader, error) {
	r := &Reloader{store: s, notify: notify, baked: baked, cur: baked}
	disk, fp, err := r.observe()
	if err != nil {
		return nil, err
	}
	rev, err := s.adopt(ctx, disk)
	if err != nil {
		return nil, err
	}
	r.rev, r.seen = rev, fp
	return r, nil
}

// SetLogf sets where Tick reports what it could not do (operator log, not the
// owner notice). Call it before the first Tick.
func (r *Reloader) SetLogf(f func(format string, args ...any)) { r.logf = f }

// Current is the configuration in force.
func (r *Reloader) Current() *schema.Effective {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// PR is the pr table (body_append, body_must_match, body_check) of a project,
// as in force now; the zero value for an unknown project.
func (r *Reloader) PR(project string) schema.PR { return r.Current().Projects[project].PR }

// StatusLines is the configuration section of `foreman status`: the revision
// in force, a refused edit, and the files whose changes wait for a restart.
func (r *Reloader) StatusLines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{fmt.Sprintf("配置 revision：%d", r.rev)}
	if r.failed != "" {
		out = append(out, "配置文件有效，但未能记录为新 revision（每个 tick 重试），沿用 revision "+fmt.Sprint(r.rev)+" 的配置："+r.failed)
	}
	if r.rejected != "" {
		out = append(out, "配置文件的最近一次修改有错误，已拒绝，沿用 revision "+fmt.Sprint(r.rev)+" 的配置："+r.rejected)
	}
	if len(r.restart) > 0 {
		out = append(out, "配置已改，需重启生效（foreman restart）："+strings.Join(r.restart, "、"))
	}
	out = append(out, schema.CIGaps(r.cur.Projects)...) // D-192: uncovered rows are OB-19's, not listed twice
	return out
}

func (r *Reloader) say(format string, a ...any) {
	if r.notify != nil {
		r.notify(fmt.Sprintf(format, a...))
	}
}

// observe reads the config directory the way Tick judges it: the files that
// are revisions (disk) and a fingerprint that also covers the stray files
// schema.Load refuses, so adding or removing one counts as a change (D-207).
func (r *Reloader) observe() (disk map[string]string, fp string, err error) {
	disk, err = scanDisk(r.store.root())
	if err != nil {
		return nil, "", err
	}
	all := make(map[string]string, len(disk))
	for k, v := range disk {
		all[k] = v
	}
	root := r.store.root()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) && p == root {
				return nil
			}
			return werr
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if schema.IsDotFile(d.Name()) && p != root { // schema.Load ignores them (D-348)
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if _, ok := disk[rel]; !d.IsDir() && !ok {
			all["\x00stray:"+rel] = ""
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return disk, hashFiles(all), nil
}

func (r *Reloader) log(format string, a ...any) {
	if r.logf != nil {
		r.logf(format, a...)
	}
}

// Tick looks at the config files once. It is cheap when nothing changed. Every
// way it can fail to apply a change is logged; a refusal or a failure to record
// stays in StatusLines only until the next judged content replaces it.
func (r *Reloader) Tick(ctx context.Context) {
	disk, h, err := r.observe()
	if err != nil {
		r.log("config reload: cannot read the config directory, will look again: %v", err)
		return // a directory in the middle of an edit: look again next tick
	}
	r.mu.Lock()
	if h == r.seen {
		r.mu.Unlock()
		return
	}
	r.seen = h // every distinct content is judged once
	r.mu.Unlock()

	eff, err := schema.Load(r.store.home)
	if _, again, serr := r.observe(); serr != nil || again != h {
		r.mu.Lock()
		r.seen = "" // changed while it was read: judge the settled content next tick
		r.mu.Unlock()
		r.log("config reload: the config directory changed while it was read, judging it again next tick (read error: %v)", serr)
		return
	}
	if err != nil {
		msg := firstLines(err.Error(), 3)
		r.mu.Lock()
		r.rejected, r.failed = msg, ""
		rev := r.rev
		r.mu.Unlock()
		r.log("config reload: edit refused, revision %d stays in force: %s", rev, msg)
		r.say("配置文件有错误，已拒绝这次修改，仍使用 revision %d 的配置：%s", rev, msg)
		return
	}
	rev, err := r.store.adopt(ctx, disk)
	if err != nil {
		r.mu.Lock()
		r.seen = "" // the revision could not be recorded: try again next tick
		first := r.failed == ""
		r.rejected, r.failed = "", firstLines(err.Error(), 3) // the files are valid now: the old refusal is stale
		r.mu.Unlock()
		if first { // retried every tick: report the first failure, not each retry
			r.log("config reload: valid config could not be recorded as a revision, retrying each tick: %v", err)
		}
		return
	}
	r.mu.Lock()
	r.cur, r.rev, r.rejected, r.failed = eff, rev, "", ""
	r.restart = schema.RestartFiles(r.baked, eff)
	restart := r.restart
	r.mu.Unlock()
	if len(restart) > 0 {
		r.say("配置已更新（revision %d），部分改动需重启 foremand 才生效（foreman restart）：%s", rev, strings.Join(restart, "、"))
		return
	}
	r.say("配置已更新（revision %d），下一轮起生效", rev)
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "；")
}
