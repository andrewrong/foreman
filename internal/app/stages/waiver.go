package stages

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// waiverTimeLayout is the layout of the work.db time columns.
const waiverTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// WaiverDB is the part of the work database RecordWaivers writes through.
type WaiverDB interface {
	Write(ctx context.Context, fn func(*sql.Tx) error) error
}

// RecordWaivers wraps a coder finish: a result that carries l0_waiver is
// recorded on its run (l0_waivers), and status shows how many were taken in
// the last 24 hours (D-224 3). Recording never changes the finish's outcome.
func RecordWaivers(db WaiverDB, now func() time.Time, finish func(context.Context, ctxmd.Env, sched.SessionJob, ctxmd.Request, ctxmd.Result) (model.Event, error)) func(context.Context, ctxmd.Env, sched.SessionJob, ctxmd.Request, ctxmd.Result) (model.Event, error) {
	return func(ctx context.Context, env ctxmd.Env, job sched.SessionJob, req ctxmd.Request, res ctxmd.Result) (model.Event, error) {
		if res.Parsed != nil && db != nil {
			if reason := strings.TrimSpace(res.Parsed.L0Waiver); reason != "" {
				_ = db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO l0_waivers (run_id, step_id, reason, at) VALUES (?, ?, ?, ?)`,
						job.RunID, job.StepID, reason, now().UTC().Format(waiverTimeLayout))
					return err
				})
			}
		}
		return finish(ctx, env, job, req, res)
	}
}
