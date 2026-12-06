package migrate

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:onboarding-ci-grandfather (D-192): a project whose latest onboarding
// check had no failure when OB-19 arrives is marked as onboarded; one with a
// failure, or never checked, is not.
func TestOnboardingCiGrandfather(t *testing.T) {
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
		if e.Name() >= "0008_" { // the schema before D-192, and nothing after it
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
	for _, r := range [][2]string{{"good", "pass"}, {"good", "unconfirmed"}, {"bad", "pass"}, {"bad", "fail"}} {
		if _, err := db.Exec(`INSERT INTO onboarding_checks(project, ob_id, status, detail, actor, checked_at) VALUES (?, ?, ?, '', '', '2026-12-01T00:00:00Z')`,
			r[0], r[0]+r[1], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := Apply(ctx, db, full, clk); err != nil {
		t.Fatal(err)
	}
	var got []string
	rows, err := db.Query(`SELECT project FROM onboarding_ci ORDER BY project`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if len(got) != 1 || got[0] != "good" {
		t.Fatalf("grandfathered projects = %v, want [good]", got)
	}

	// The upgrade kept the rows of the live schema, and a second start (the
	// daemon restarting on the new binary) changes nothing and does not apply
	// 0008 again.
	count := func(q string) int {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM onboarding_checks`); n != 4 {
		t.Errorf("onboarding_checks rows after upgrade = %d, want 4", n)
	}
	if _, err := db.Exec(`INSERT INTO ci_kit(project, checked_at, inventory) VALUES ('good', '2026-12-02T00:00:00Z', 'ci.yml#test')`); err != nil {
		t.Fatal(err)
	}
	if err := Apply(ctx, db, full, clk); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if n := count(`SELECT COUNT(*) FROM onboarding_ci`) + count(`SELECT COUNT(*) FROM ci_kit`) + count(`SELECT COUNT(*) FROM onboarding_checks`); n != 1+1+4 {
		t.Errorf("rows after the second start = %d, want 6", n)
	}
	if n := count(`SELECT COUNT(*) FROM schema_migrations WHERE version = 8`); n != 1 {
		t.Errorf("0008 recorded %d times", n)
	}
}
