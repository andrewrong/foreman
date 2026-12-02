package revision

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// test:config-reload-clears-stale-rejection (D-207): a stray file next to the
// config makes schema.Load refuse the directory; removing it must clear the
// rejection on the next tick even though the config files themselves did not
// change since the refusal (the incident: a backup copy of a project file).
func TestConfigReloadClearsStaleRejection(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()
	stray := filepath.Join(r.home, schema.Dir, "projects", "demo.toml.bak-20261202")

	r.write("runtime.toml", rt(8)) // an edit that needs a restart
	r.write("projects/demo.toml.bak-20261202", projBody)
	r.rl.Tick(ctx)
	if st := r.status(); !strings.Contains(st, "已拒绝") || !strings.Contains(st, "not a project file") {
		t.Fatalf("the stray file must be refused: %q", st)
	}

	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	r.rl.Tick(ctx)
	st := r.status()
	if strings.Contains(st, "已拒绝") || !strings.Contains(st, "需重启生效") || !strings.Contains(st, "runtime.toml") {
		t.Fatalf("after removing the stray file: %q", st)
	}
	if rev, _ := r.s.Current(ctx); rev != 2 {
		t.Fatalf("the valid directory must be recorded as revision 2, got %d", rev)
	}
}

// test:config-reload-surfaces-record-failure (D-207): a valid directory that
// cannot be recorded as a revision is logged and shown by status instead of
// the stale rejection or silence, and is retried until it succeeds.
func TestConfigReloadSurfacesRecordFailure(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()
	var logs []string
	r.rl.SetLogf(func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })

	r.write("projects/demo.toml", projBody+"[pr]\nbody_apend = \"typo\"\n")
	r.rl.Tick(ctx)
	if !strings.Contains(r.status(), "已拒绝") {
		t.Fatalf("status: %q", r.status())
	}

	rename := func(from, to string) {
		t.Helper()
		err := r.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`ALTER TABLE ` + from + ` RENAME TO ` + to)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	logs = nil
	rename("config_revisions", "config_revisions_gone")
	r.write("projects/demo.toml", projBody+"[pr]\nbody_append = \"fixed\"\n")
	r.rl.Tick(ctx)
	r.rl.Tick(ctx)
	st := r.status()
	if strings.Contains(st, "已拒绝") || !strings.Contains(st, "未能记录") || len(logs) != 1 {
		t.Fatalf("status %q, logs %q", st, logs)
	}

	rename("config_revisions_gone", "config_revisions")
	r.rl.Tick(ctx)
	if st := r.status(); strings.Contains(st, "未能记录") || !strings.Contains(st, "配置 revision：2") {
		t.Fatalf("after recovery: %q", st)
	}
}
