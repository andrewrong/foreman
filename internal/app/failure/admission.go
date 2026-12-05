package failure

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Rectifications submits the requirement that brings a project up to the
// admission standard (D-323, D-324): one per failure event covering every item
// a development session can fix, at most one open per project, counted apart
// from the repair requirement of D-321.
type Rectifications struct {
	DB    *sqlite.DB
	Work  *sqlite.DB
	Clock clock.Clock
	Sched func() *sched.Scheduler
	Logf  func(format string, args ...any)

	mu sync.Mutex
}

type admissionRecord struct {
	Req string `json:"req"`
	At  string `json:"at"`
}

func admissionKey(project string) string { return "admission/" + project }

// Report is the onboarding check's Rectify: it records the findings and, when
// the project has no open rectification requirement, submits one for them. Owner
// items and S4 (the health check's own requirement) are never put in it.
func (r *Rectifications) Report(ctx context.Context, project string, fs []model.AdmissionFinding) {
	var items []model.AdmissionFinding
	for _, f := range fs {
		if !f.Owner && f.Std != "S4" {
			items = append(items, f)
		}
	}
	if len(items) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.record(ctx, project)
	if rec.Req != "" && reqOpen(ctx, r.Work, r.Logf, rec.Req) {
		return // open: new findings are only seen again by the next check
	}
	s := r.Sched()
	if s == nil {
		r.Logf("admission rectification: scheduler not ready")
		return
	}
	id, problems, err := s.Drafts().SubmitProgram(ctx, project, rectifyDraft(items))
	if err == nil && len(problems) > 0 {
		err = fmt.Errorf("draft rejected: %s", strings.Join(problems, "; "))
	}
	if err != nil {
		r.Logf("admission rectification: %s: %v", project, err)
		return
	}
	b, _ := json.Marshal(admissionRecord{Req: id, At: r.Clock.Now().UTC().Format(time.RFC3339)})
	if err := r.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, admissionKey(project), string(b))
		return err
	}); err != nil {
		r.Logf("admission rectification: record %s: %v", id, err)
	}
}

func (r *Rectifications) record(ctx context.Context, project string) (rec admissionRecord) {
	var v string
	err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, admissionKey(project)).Scan(&v)
		if e == sql.ErrNoRows {
			return nil
		}
		return e
	})
	if err != nil {
		r.Logf("admission rectification: read record: %v", err)
	}
	_ = json.Unmarshal([]byte(v), &rec)
	return rec
}

// rectifyDraft is the size s requirement for the code-class findings of one
// failure event: grouped by standard item, each group with its fixed hint; the
// goal stays within its limit and the acceptance carries the full list.
func rectifyDraft(fs []model.AdmissionFinding) model.Draft {
	var order []string
	byStd := map[string][]model.AdmissionFinding{}
	var touches []string
	for _, f := range fs {
		if _, ok := byStd[f.Std]; !ok {
			order = append(order, f.Std)
		}
		byStd[f.Std] = append(byStd[f.Std], f)
		if !slices.Contains(touches, f.Touch) {
			touches = append(touches, f.Touch)
		}
	}
	slices.Sort(order)
	var groups, full []string
	for _, std := range order {
		var reasons []string
		for _, f := range byStd[std] {
			reasons = append(reasons, f.Reason)
		}
		hint := byStd[std][0].Hint
		groups = append(groups, fmt.Sprintf("%s: %s (hint: %s)", std, strings.Join(reasons, "; "), hint))
		full = append(full, fmt.Sprintf("%s：%s（整改提示：%s）", std, strings.Join(reasons, "；"), hint))
	}
	title := fmt.Sprintf("整改项目准入标准（%s）", strings.Join(order, "、"))
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Priority: string(model.P1),
		Spec: model.Spec{
			Title:  title,
			Goal:   fitList("Bring the project up to the admission standard. Fix, grouped by item: ", groups, ".", 500),
			Change: touches,
			Outcome: []model.Acceptance{{ID: "A1", EARS: "系统应当使项目满足接入标准的以下各项：" + strings.Join(full, "；"),
				Verify: model.VerifyReading, VerifyDetail: "foreman onboard 的下一次检查不再报这些项：" + strings.Join(full, "；"), SandboxOK: false}},
		},
		SingleStep: &model.SingleStep{Goal: fitList("Bring the project up to the admission standard: ", groups, ".", 300), Acceptance: []string{"A1"}, Touches: touches}}
}

// reqOpen says whether requirement id is still being worked: it exists, is not
// dropped and is not merged. Unknown counts as open, so a read error never
// piles up another requirement.
func reqOpen(ctx context.Context, work *sqlite.DB, logf func(string, ...any), id string) (open bool) {
	err := work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requirements r WHERE r.id = ?
			AND COALESCE(r.dropped_reason, '') = ''
			AND NOT (EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id) AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'))
			AND NOT (r.flow = 'blueprint' AND COALESCE(json_extract(r.bp, '$.state'), '') IN ('done', 'dropped', 'rejected')))`, id).Scan(&open)
	})
	if err != nil {
		logf("failure routing: is %s open: %v", id, err)
		return true
	}
	return open
}
