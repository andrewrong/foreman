package tools

import (
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/prod/sqlx"
)

func (w *world) sql(db, stmt string, r Request) (string, error) {
	w.t.Helper()
	r.Project, r.Tool, r.Target, r.Stmt = "demo", "sql", db, stmt
	if r.As == "" && r.Credential == "" {
		r.As = "ann"
	}
	return w.do(r)
}

// PR-8/PR-14: rw is for window callers; a run credential asking for an rw
// database is executed read-only, and a ro database never writes.
func TestProdSqlRwWindowOnly(t *testing.T) {
	w := newWorld(t)
	ins := `INSERT INTO t (name) VALUES ('x')`
	if _, err := w.sql("rwdb", ins, Request{}); err != nil {
		t.Fatalf("window write on rw db: %v", err)
	}
	if w.rows() != 13 {
		t.Fatalf("rows = %d, want 13", w.rows())
	}
	if e := w.last(); e.Access != "rw" || e.Result != "ok" || e.Caller != "window:ann" {
		t.Errorf("audit = %+v", e)
	}
	cred, _ := w.b.Issue("run-5")
	if _, err := w.sql("rwdb", ins, Request{Credential: cred}); err == nil {
		t.Error("a run credential wrote to an rw database")
	}
	if e := w.last(); e.Access != "ro" || e.Result != "error" || e.Caller != "run:run-5" {
		t.Errorf("audit of the run write = %+v", e)
	}
	if _, err := w.sql("app", ins, Request{}); err == nil {
		t.Error("a window wrote to a ro database")
	}
	if w.rows() != 13 {
		t.Errorf("rows = %d after refused writes, want 13", w.rows())
	}
	if got, err := w.sql("app", `SELECT count(*) AS n FROM t`, Request{Credential: cred}); err != nil || !strings.Contains(got, "13") {
		t.Errorf("run read = %q, %v", got, err)
	}
	if _, err := w.sql("nodb", `SELECT 1`, Request{}); !isDenied(err, "unknown-database") {
		t.Errorf("unknown database: %v", err)
	}
	if _, err := w.sql("my", `SELECT 1`, Request{}); err == nil {
		t.Error("mysql was executed")
	}
}

// PR-8: rows are capped at lines_max, the result says so, the audit row too.
func TestProdSqlRowsCapBroker(t *testing.T) {
	w := newWorld(t) // lines_max = 5, 12 rows
	got, err := w.sql("app", `SELECT id, name FROM t ORDER BY id`, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "truncated") || strings.Contains(got, "\n6\t") {
		t.Errorf("cap not applied:\n%s", got)
	}
	if e := w.last(); !e.Truncated || e.Rows != 5 || e.Tool != "sql" || e.Target != "app" {
		t.Errorf("audit = %+v", e)
	}
}

// PR-8/PR-10: the DSN comes from dsn_from and reaches the runner with the
// timeout and the access this caller gets; a timeout is audited as such.
func TestProdSqlDSNAndTimeout(t *testing.T) {
	w := newWorld(t)
	w.spy = func(sqlx.Spec, string) (sqlx.Result, error) {
		return sqlx.Result{Columns: []string{"one"}, Rows: [][]string{{"1"}}}, nil
	}
	if _, err := w.sql("pg", `select 1`, Request{}); err != nil {
		t.Fatal(err)
	}
	cred, _ := w.b.Issue("run-6")
	if _, err := w.sql("pg", `select 1`, Request{Credential: cred}); err != nil {
		t.Fatal(err)
	}
	if len(w.sqlSpec) != 2 {
		t.Fatalf("runner calls = %d", len(w.sqlSpec))
	}
	win, run := w.sqlSpec[0], w.sqlSpec[1]
	if win.Kind != "postgres" || win.DSN != dsnValue || win.ReadOnly || win.Timeout.Seconds() != 10 || win.MaxRows != 5 {
		t.Errorf("window spec = %+v", win)
	}
	if !run.ReadOnly {
		t.Errorf("run spec = %+v, want ReadOnly", run)
	}
	w.spy = func(sqlx.Spec, string) (sqlx.Result, error) { return sqlx.Result{}, sqlx.ErrTimeout }
	if _, err := w.sql("pg", `select pg_sleep(99)`, Request{}); !errors.Is(err, sqlx.ErrTimeout) && err == nil {
		t.Errorf("timeout err = %v", err)
	}
	if e := w.last(); e.Result != "timeout" {
		t.Errorf("audit = %+v", e)
	}
}
