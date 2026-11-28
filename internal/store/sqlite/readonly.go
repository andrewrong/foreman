package sqlite

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// OpenReadOnly opens dir/<name>.db (a database name such as migrate.Work) for
// reading only, for `foreman status` while the daemon is not running (D-095).
// It takes no lock and runs no migration, so it never changes the schema and
// can coexist with a running writer. A missing file is an error: this never
// creates a database. Write on the returned DB fails (it has no writer).
//
// The connection is mode=ro with query_only. SQLite reads a WAL database in
// this mode through the -wal and -shm files, creating -shm when it is absent
// and the directory allows it.
func OpenReadOnly(dir, name string) (*DB, error) {
	path := filepath.Join(dir, name+".db")
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("sqlite: %w", err)
	}
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	r, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	if err := r.Ping(); err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("sqlite: %s: %w", filepath.Base(path), err)
	}
	return &DB{path: path, reader: r}, nil
}
