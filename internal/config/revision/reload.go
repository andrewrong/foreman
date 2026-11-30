package revision

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

	mu       sync.Mutex
	baked    *schema.Effective // what foremand started with
	cur      *schema.Effective // in force
	rev      int64
	seen     string // hash of the files last examined
	rejected string // why the last edit was refused; empty when the files in force are the files on disk
	restart  []string
}

// NewReloader starts following the config directory of s. baked is the
// configuration foremand loaded at start; the directory is recorded as a
// revision when it differs from the latest one (so the revision shown is that
// of the running configuration). notify takes owner-facing text; nil drops it.
func NewReloader(ctx context.Context, s *Store, baked *schema.Effective, notify func(string)) (*Reloader, error) {
	disk, err := scanDisk(s.root())
	if err != nil {
		return nil, err
	}
	rev, err := s.adopt(ctx, disk)
	if err != nil {
		return nil, err
	}
	return &Reloader{store: s, notify: notify, baked: baked, cur: baked, rev: rev, seen: hashFiles(disk)}, nil
}

// Current is the configuration in force.
func (r *Reloader) Current() *schema.Effective {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// PR is the pr.body_append and pr.body_must_match of a project, as in force
// now; the zero values for an unknown project.
func (r *Reloader) PR(project string) (string, []string) {
	pr := r.Current().Projects[project].PR
	return pr.BodyAppend, pr.BodyMustMatch
}

// StatusLines is the configuration section of `foreman status`: the revision
// in force, a refused edit, and the files whose changes wait for a restart.
func (r *Reloader) StatusLines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{fmt.Sprintf("配置 revision：%d", r.rev)}
	if r.rejected != "" {
		out = append(out, "配置文件的最近一次修改有错误，已拒绝，沿用 revision "+fmt.Sprint(r.rev)+" 的配置："+r.rejected)
	}
	if len(r.restart) > 0 {
		out = append(out, "配置已改，需重启生效（foreman restart）："+strings.Join(r.restart, "、"))
	}
	if profiles, err := schema.LoadEmbedded(); err == nil { // D-167: CI checks that only CI would catch
		out = append(out, schema.CIGaps(r.cur.Projects, profiles)...)
	}
	return out
}

func (r *Reloader) say(format string, a ...any) {
	if r.notify != nil {
		r.notify(fmt.Sprintf(format, a...))
	}
}

// Tick looks at the config files once. It is cheap when nothing changed.
func (r *Reloader) Tick(ctx context.Context) {
	disk, err := scanDisk(r.store.root())
	if err != nil {
		return // a directory in the middle of an edit: look again next tick
	}
	h := hashFiles(disk)
	r.mu.Lock()
	if h == r.seen {
		r.mu.Unlock()
		return
	}
	r.seen = h // every distinct content is judged once
	r.mu.Unlock()

	eff, err := schema.Load(r.store.home)
	if again, serr := scanDisk(r.store.root()); serr != nil || hashFiles(again) != h {
		r.mu.Lock()
		r.seen = "" // changed while it was read: judge the settled content next tick
		r.mu.Unlock()
		return
	}
	if err != nil {
		msg := firstLines(err.Error(), 3)
		r.mu.Lock()
		r.rejected = msg
		rev := r.rev
		r.mu.Unlock()
		r.say("配置文件有错误，已拒绝这次修改，仍使用 revision %d 的配置：%s", rev, msg)
		return
	}
	rev, err := r.store.adopt(ctx, disk)
	if err != nil {
		r.mu.Lock()
		r.seen = "" // the revision could not be recorded: try again next tick
		r.mu.Unlock()
		return
	}
	r.mu.Lock()
	r.cur, r.rev, r.rejected = eff, rev, ""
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
