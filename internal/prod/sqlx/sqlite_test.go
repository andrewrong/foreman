package sqlx

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// newDB makes a sqlite file with table t(id, name) holding n rows.
func newDB(t *testing.T, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := db.Exec(`INSERT INTO t (name) VALUES (?)`, "n"+string(rune('a'+i%26))); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func count(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func roSpec(path string) Spec {
	return Spec{Kind: "sqlite", Path: path, ReadOnly: true, Timeout: 10 * time.Second, MaxRows: 100}
}

// D-336: a ro sqlite database accepts one SELECT or WITH statement; writes,
// several statements, ATTACH, DETACH and PRAGMA are refused before execution
// and the data is unchanged.
func TestProdSqliteRoRejectsNonSelect(t *testing.T) {
	path := newDB(t, 3)
	ctx := context.Background()
	res, err := Run(ctx, roSpec(path), "select id, name from t order by id; ")
	if err != nil || len(res.Rows) != 3 || res.Columns[1] != "name" || res.Rows[0][0] != "1" {
		t.Fatalf("select = %+v, %v", res, err)
	}
	if res, err = Run(ctx, roSpec(path), "-- c\n WITH x AS (select 7 AS v) select v from x"); err != nil || res.Rows[0][0] != "7" {
		t.Fatalf("with = %+v, %v", res, err)
	}
	if res, err = Run(ctx, roSpec(path), "select 'a;b' as s /* ; */"); err != nil || res.Rows[0][0] != "a;b" {
		t.Fatalf("semicolon in literal = %+v, %v", res, err)
	}
	for _, stmt := range []string{
		"insert into t (name) values ('x')",
		"update t set name = 'x'",
		"delete from t",
		"drop table t",
		"create table u (a)",
		"select 1; select 2",
		"select 1; delete from t",
		"pragma user_version = 5",
		"attach database ':memory:' as m",
		"detach database m",
		"",
		"   ;",
	} {
		if _, err := Run(ctx, roSpec(path), stmt); !errors.Is(err, ErrRejected) {
			t.Errorf("%q: err = %v, want ErrRejected", stmt, err)
		}
	}
	// A WITH statement that writes passes the keyword check and is stopped by
	// query_only.
	if _, err := Run(ctx, roSpec(path), "with x as (select 1) insert into t (name) select 'z' from x"); err == nil {
		t.Error("writing WITH statement succeeded on a ro database")
	}
	if n := count(t, path); n != 3 {
		t.Errorf("rows after refused writes = %d, want 3", n)
	}
}

// D-336: ATTACH never reaches the driver on a ro database, so no file appears.
func TestProdSqliteRoAttachFails(t *testing.T) {
	path := newDB(t, 1)
	other := filepath.Join(t.TempDir(), "other.db")
	for _, stmt := range []string{"attach database '" + other + "' as o", "ATTACH '" + other + "' AS o; select 1"} {
		if _, err := Run(context.Background(), roSpec(path), stmt); !errors.Is(err, ErrRejected) {
			t.Errorf("%q: err = %v, want ErrRejected", stmt, err)
		}
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("attach target was created: %v", err)
	}
}

// D-336: extension loading stays at the driver default (disabled).
func TestProdSqliteLoadExtensionFails(t *testing.T) {
	path := newDB(t, 1)
	for _, ro := range []bool{true, false} {
		spec := roSpec(path)
		spec.ReadOnly = ro
		if _, err := Run(context.Background(), spec, "select load_extension('/nonexistent/ext')"); err == nil {
			t.Errorf("ReadOnly=%v: load_extension succeeded", ro)
		}
	}
}

// D-336: a rw database is not restricted by statement type.
func TestProdSqliteRwAllowsWrite(t *testing.T) {
	path := newDB(t, 1)
	spec := roSpec(path)
	spec.ReadOnly = false
	res, err := Run(context.Background(), spec, "insert into t (name) values ('w1'), ('w2')")
	if err != nil || res.Affected != 2 {
		t.Fatalf("insert = %+v, %v", res, err)
	}
	if n := count(t, path); n != 3 {
		t.Errorf("rows = %d, want 3", n)
	}
	if res, err = Run(context.Background(), spec, "select name from t where name like 'w%' order by name"); err != nil || len(res.Rows) != 2 {
		t.Errorf("rw select = %+v, %v", res, err)
	}
}

// The row cap applies to every kind: only MaxRows rows come back and the
// result says it was cut.
func TestProdSqlRowsCap(t *testing.T) {
	path := newDB(t, 10)
	spec := roSpec(path)
	spec.MaxRows = 4
	res, err := Run(context.Background(), spec, "select id from t order by id")
	if err != nil || len(res.Rows) != 4 || !res.Truncated || res.Rows[3][0] != "4" {
		t.Fatalf("capped = %+v, %v", res, err)
	}
	spec.MaxRows = 10
	if res, err = Run(context.Background(), spec, "select id from t"); err != nil || len(res.Rows) != 10 || res.Truncated {
		t.Errorf("exact fit = %d rows, truncated %v, %v", len(res.Rows), res.Truncated, err)
	}
}
