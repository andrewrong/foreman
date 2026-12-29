package onboard

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func s7Of(t *testing.T, res []ObResult) ObResult {
	t.Helper()
	for _, r := range res {
		if r.ID == "S7" {
			return r
		}
	}
	t.Fatalf("no S7 item in %+v", res)
	return ObResult{}
}

// test:admission-s7-new-project-gated (D-425 S7): a new project without a
// passing rehearsal record stays in onboarding (not served) with the S7 line
// telling the owner which command to run; a failed record keeps the first line
// of its report; a passing record onboards it.
func TestAdmissionS7NewProjectGated(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC))
	o := admissionDB(t, clk)
	tgt := admissionTarget(t, admissionProbe(treeOf(map[string]string{"README.md": ""}), model.Hygiene{}), "fresh")
	tgt.Rehearse = true
	res, err := o.Check(ctx, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if r := s7Of(t, res); r.Status != ObFail || !strings.Contains(r.Detail, "foreman onboard rehearse fresh") {
		t.Fatalf("no record must fail with the command: %+v", r)
	}
	if o.Served("fresh") {
		t.Fatal("a new project without a rehearsal stays in onboarding")
	}
	if err := o.RecordRehearsal(ctx, "fresh", false, "项目 fresh 的接入演练未通过：1/3 步失败。\n- [失败] CI", "b1"); err != nil {
		t.Fatal(err)
	}
	res, _ = o.Check(ctx, tgt)
	if r := s7Of(t, res); r.Status != ObFail || !strings.Contains(r.Detail, "1/3 步失败") || o.Served("fresh") {
		t.Fatalf("failed record: %+v served=%v", r, o.Served("fresh"))
	}
	if err := o.RecordRehearsal(ctx, "fresh", true, "ok", "b1"); err != nil {
		t.Fatal(err)
	}
	res, _ = o.Check(ctx, tgt)
	if r := s7Of(t, res); r.Status != ObPass || !o.Served("fresh") {
		t.Fatalf("passing record: %+v served=%v", r, o.Served("fresh"))
	}
	off := tgt
	off.Rehearse = false
	off.Project = "legacy"
	res, _ = o.Check(ctx, off)
	for _, r := range res {
		if r.ID == "S7" {
			t.Fatal("S7 is off unless the target asks for it")
		}
	}
}

// test:admission-s7-existing-project-rectify (D-425 S7, D-323): an onboarded
// project without a rehearsal only gets a warning with the deadline (first
// check + 30 days, or rectify_until); after the deadline intake is refused with
// the S7 reason; a passing rehearsal lifts it.
func TestAdmissionS7ExistingProjectRectify(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(t0)
	o := admissionDB(t, clk)
	if err := o.markOnboarded(ctx, "old", t0.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	tgt := admissionTarget(t, admissionProbe(treeOf(map[string]string{"README.md": ""}), model.Hygiene{}), "old")
	tgt.Rehearse = true
	res, err := o.Check(ctx, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if r := s7Of(t, res); r.Status != ObWarn || !strings.Contains(r.Detail, "2027-02-09") {
		t.Fatalf("grace period warns with the deadline: %+v", r)
	}
	if ok, _ := o.Accepting("old"); !ok || !o.Served("old") {
		t.Fatal("inside the grace period the project still accepts")
	}
	clk.Advance(31 * 24 * time.Hour)
	if _, err := o.Check(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	if ok, why := o.Accepting("old"); ok || !strings.Contains(why, "S7") {
		t.Fatalf("after the deadline: accepting=%v %q", ok, why)
	}
	if !o.Served("old") {
		t.Fatal("running work stays served; only intake is refused")
	}
	if err := o.RecordRehearsal(ctx, "old", true, "ok", "b1"); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Check(ctx, tgt); err != nil {
		t.Fatal(err)
	}
	if ok, _ := o.Accepting("old"); !ok {
		t.Fatal("a passing rehearsal lifts the refusal")
	}
}

// test:admission-s7-record-validity (D-425, D-681): a passing record stays
// valid when the base head or the project's configuration changes, including
// a record an older foreman stored with a configuration hash; a failed record
// and no record still fail.
func TestAdmissionS7RecordValidity(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC))
	o := admissionDB(t, clk)
	tgt := admissionTarget(t, admissionProbe(treeOf(map[string]string{"README.md": ""}), model.Hygiene{}), "v")
	tgt.Rehearse = true
	if err := o.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO onboarding_rehearsal(project, passed, at, detail, base_sha, config_hash)
			VALUES ('v', 1, '2026-12-27T12:37:00Z', 'ok', 'base-old', 'hash-of-another-config')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res, _ := o.Check(ctx, tgt)
	if r := s7Of(t, res); r.Status != ObPass || !o.Served("v") {
		t.Fatalf("an old passed record must still pass: %+v", r)
	}
}
