package tools

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/prod/audit"
	"github.com/andrewrong/foreman/internal/prod/sqlx"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// token builds a GitHub PAT shaped value at run time so no secret-looking
// literal sits in the source.
func token() string { return "ghp_" + "R7kQ2mX9vL4tP8wZ" + "3bN6cD1fG5hJ0sA2" + "yU9a" }

const dsnValue = "postgres://app:" + "pw-SECRETVALUE@127.0.0.1:1/db?sslmode=disable" // fake value

type notice struct{ subject, text string }

// world is a broker over real files: a log, a sqlite database, a service
// secrets directory and a real work.db for the audit rows.
type world struct {
	t       *testing.T
	b       *Broker
	clk     *clock.Fake
	aud     *audit.Store
	proj    *schema.Project
	log     string
	db      string
	secdir  string
	mu      sync.Mutex
	notices []notice
	health  map[string]string
	keeper  map[string][]KeeperLog // by project: what keeper's services.toml gives
	sqlSpec []sqlx.Spec            // specs of sql calls seen by the spy runner (nil: real runner)
	spy     func(sqlx.Spec, string) (sqlx.Result, error)
}

func newWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{t: t, clk: clock.NewFake(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)), health: map[string]string{}}
	st, err := sqlite.Open(context.Background(), t.TempDir(), w.clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	w.aud = audit.New(st.Work)
	w.log = filepath.Join(dir, "api.log")
	w.db = filepath.Join(dir, "app.db")
	w.secdir = filepath.Join(dir, "secrets")
	if err := os.Mkdir(w.secdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.secdir, "svc.env"), []byte("DATABASE_URL="+dsnValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.makeDB(12)
	w.proj = &schema.Project{
		Services: []schema.Service{{Name: "api", LogPath: w.log}},
		Databases: []schema.Database{
			{Name: "app", Kind: "sqlite", Path: w.db, Access: "ro"},
			{Name: "rwdb", Kind: "sqlite", Path: w.db, Access: "rw"},
			{Name: "pg", Kind: "postgres", Access: "rw", DSNFrom: &schema.DSNFrom{Dir: w.secdir, File: "svc.env", Key: "DATABASE_URL"}},
			{Name: "my", Kind: "mysql", Path: "mysql-locator", Access: "ro"},
		},
		Prod: schema.Prod{LinesMax: 5, SQLTimeout: schema.Duration(10 * time.Second)},
	}
	w.b = New(Deps{
		Project: func(name string) (*schema.Project, bool) { return w.proj, name == "demo" },
		Health:  func(string) map[string]string { return w.health },
		Keeper:  func(project string) []KeeperLog { return w.keeper[project] },
		Audit:   w.aud,
		Clock:   w.clk,
		Notice: func(_ context.Context, subject, text string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notices = append(w.notices, notice{subject, text})
			return nil
		},
		SQL: func(ctx context.Context, s sqlx.Spec, stmt string) (sqlx.Result, error) {
			if w.spy != nil {
				w.mu.Lock()
				w.sqlSpec = append(w.sqlSpec, s)
				w.mu.Unlock()
				return w.spy(s, stmt)
			}
			return sqlx.Run(ctx, s, stmt)
		},
	})
	return w
}

func (w *world) makeDB(n int) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.db)
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		w.t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := db.Exec(`INSERT INTO t (name) VALUES (?)`, "n"+string(rune('a'+i%26))); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) rows() int {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.db)
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) writeLog(lines ...string) {
	w.t.Helper()
	if err := os.WriteFile(w.log, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) do(r Request) (string, error) {
	w.t.Helper()
	return w.b.Do(context.Background(), r)
}

func (w *world) audited() []audit.Entry {
	w.t.Helper()
	es, err := w.aud.List(context.Background(), "demo", time.Time{})
	if err != nil {
		w.t.Fatal(err)
	}
	return es
}

func (w *world) last() audit.Entry {
	w.t.Helper()
	es := w.audited()
	if len(es) == 0 {
		w.t.Fatal("no audit row")
	}
	return es[len(es)-1]
}

func (w *world) noticeList() []notice {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]notice(nil), w.notices...)
}

func isDenied(err error, reason string) bool {
	var d *Denied
	return errors.As(err, &d) && d.Reason == reason
}
