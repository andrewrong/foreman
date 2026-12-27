package bpexec

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint/fx"
)

const (
	tierNormal = "normal" // meter.TierNormal and TierHigh, as the run row records them
	tierHigh   = "high"
	largeLines = 400 // from this estimate the coder of the high tier is Opus
)

// launch is what a model session of a requirement is started with: the tier,
// and in the high tier Opus for a large or repair coder run, else the configured
// coder model (D-651). The
// reviewer's effort follows from the run's tier. A coder session that already
// started keeps what it started with, whatever the tier does since; only between
// normal tiers does the configured model apply, as before.
type launch struct{ model, tier string }

func (e *Exec) launch(ctx context.Context, tx *sql.Tx, role string, v view) (launch, error) {
	l := launch{model: e.Host.Model(role), tier: tierNormal}
	if e.Tier == nil {
		return l, nil
	}
	var err error
	if l.tier, err = e.Tier(ctx, tx); err != nil {
		return launch{}, err
	}
	if p := v.m.Started; role == "coder" && p.Session != "" && p.Session == v.m.Active && (p.Tier != tierNormal || l.tier != tierNormal) {
		return launch{p.Model, p.Tier}, nil
	}
	if l.tier == tierHigh && role == "coder" {
		if v.estLines >= largeLines || v.m.RepairKind != "" {
			l.model = "opus"
		}
	}
	return l, nil
}

// commitLaunch writes what follows from a model session's process having
// started, which the run row's pid together with the launch lock shows (a pid
// alone may be left from an earlier process): the coder session keeps its
// model and tier (an Opus one widens the cap), and a session start is
// remembered for the tier's hysteresis. before says the pid was already there
// when this step began.
func (e *Exec) commitLaunch(ctx context.Context, id, runID, role string, v view, before bool) error {
	coder := role == "coder"
	if !coder && (role != "reviewer" || before) {
		return nil
	}
	return e.DB.Write(ctx, func(tx *sql.Tx) error {
		var l launch
		var started bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(model, ''), COALESCE(tier, ''), pid IS NOT NULL FROM runs WHERE id = ?`, runID).Scan(&l.model, &l.tier, &started); err != nil || !started || !e.Host.Launched(runID) {
			return err
		}
		known := coder && v.m.Started.Session == v.m.Active // a session that ran before
		if !before && !known && e.TierStarted != nil {
			if err := e.TierStarted(ctx, tx, l.tier); err != nil {
				return err
			}
		}
		if !coder || known && v.m.Started.Model == l.model && v.m.Started.Tier == l.tier {
			return nil
		}
		return fx.Launched(ctx, tx, id, l.model, l.tier, l.tier == tierHigh && l.model == "opus")
	})
}
