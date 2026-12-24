package opscmd_test

import (
	"bytes"
	"context"
	"database/sql"
	"github.com/andrewrong/foreman/internal/cli/opscmd"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:req-show-command (D-363): `foreman req <id>` reads work.db read-only and
// prints, in Chinese, the title, goal, what changed, the verdict, the proof of
// every acceptance item and the live version; a requirement still going says how
// long and what comes next; an unknown id is refused.
func TestReqShowCommand(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	st, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clock.NewFake(now))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, id := range []string{"R-x-1", "R-x-2"} {
		req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
			SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Outcome: []model.Acceptance{
				{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "TestSum", SandboxOK: true}}}}
		if err := state.InsertRequirement(ctx, st.Work, req); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		err := st.Work.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE requirements SET bp = json_object('state', 'done', 'entered_at', '2026-12-06T09:00:00Z') WHERE id = 'R-x-1'`)
	exec(`UPDATE requirements SET bp = json_object('state', 'ci_wait', 'entered_at', '2026-12-08T06:00:00Z') WHERE id = 'R-x-2'`)
	exec(`INSERT INTO pull_requests (req_id, number, head_branch, state) VALUES ('R-x-1', 7, 'foreman/x', 'merged')`)
	exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files, state, live_at, live_commit)
		VALUES ('R-x-1', 'x', '2026-12-06T09:00:00.000000000Z', 'abcdef0123456789', '["internal/calc/sum.go","cmd/x/main.go"]', 'live', '2026-12-06T09:30:00Z', 'abcdef0123456789')`)
	exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, note)
		VALUES ('r1', 'R-x-1', 'check', 'ended', 1, 'd', 1, '2026-12-06T08:10:00Z', '2026-12-06T08:10:00Z', 'ok', 'acceptance executed: A1 pass (exit 0)')`)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_HOME", home)

	var out, errb bytes.Buffer
	if code := opscmd.ReqShowAt(home, "R-x-1", now, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"R-x-1「add Sum」", "目标：Sum adds two ints", "PR #7", "合并提交：abcdef0", "internal/calc", "cmd/x",
		"判定：已完成", "A1：测试 TestSum 通过", "线上版本：abcdef0", "2026-12-06"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("done output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := opscmd.ReqShowAt(home, "R-x-2", now, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	for _, want := range []string{"判定：进行中", "已持续 6 小时", "下一步：等待 CI 结果", "A1：未证明"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("in-progress output lacks %q:\n%s", want, out.String())
		}
	}
	errb.Reset()
	if code := opscmd.ReqShowAt(home, "R-nope", now, &out, &errb); code != 1 || !strings.Contains(errb.String(), "R-nope") {
		t.Errorf("unknown id: code %d stderr %q", code, errb.String())
	}
	var o2, e2 bytes.Buffer
	if code := run([]string{"req", "R-x-1"}, &o2, &e2); code != 0 || !strings.Contains(o2.String(), "判定：已完成") {
		t.Errorf("foreman req R-x-1 through the entry point: code %d out %q err %q", code, o2.String(), e2.String())
	}
}
