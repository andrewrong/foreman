package migrate

import (
	"context"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:toolver-follow-seeded-by-migration (D-535): every project the daemon had
// already onboarded follows the central tool table when the table arrives; a
// project that shows up later has no row (undecided).
func TestToolverFollowSeededByMigration(t *testing.T) {
	full, err := FS(Global)
	if err != nil {
		t.Fatal(err)
	}
	old := fstest.MapFS{}
	entries, err := fs.ReadDir(full, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= "0012_" { // the schema before D-535
			continue
		}
		b, err := fs.ReadFile(full, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		old[e.Name()] = &fstest.MapFile{Data: b}
	}
	db := openRaw(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	ctx := context.Background()
	if err := Apply(ctx, db, old, clk); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO onboarding_checks(project, ob_id, status, detail, actor, checked_at) VALUES ('alpha', 'OB-4', 'fail', '', '', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO onboarding_baseline(project, ref, files, skipped, summary, checked_at) VALUES ('beta', 'x', 1, 0, '{}', '2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, db, full, clk); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT project FROM tool_follow WHERE follow = 1 ORDER BY project`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Fatalf("following after migration = %v, want [alpha beta]", got)
	}
}
