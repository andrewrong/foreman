package bpexec

import (
	"context"
	"database/sql"
)

const (
	tierHigh   = "high" // the tier of meter.TierHigh, as the run row records it
	largeLines = 400    // from this estimate the coder of the high tier is Opus
)

// launch is what a model session of a requirement is started with: the tier,
// and in the high tier Opus for a large or repair coder run (D-651). The
// reviewer's effort follows from the run's tier.
type launch struct{ model, tier string }

func (e *Exec) launch(ctx context.Context, tx *sql.Tx, role string, v view) (launch, error) {
	l := launch{model: e.Host.Model(role), tier: "normal"}
	if e.Tier == nil {
		return l, nil
	}
	var err error
	if l.tier, err = e.Tier(ctx, tx); err != nil {
		return launch{}, err
	}
	if l.tier == tierHigh && role == "coder" {
		l.model = "sonnet"
		if v.estLines >= largeLines || v.m.RepairKind != "" {
			l.model = "opus"
		}
	}
	return l, nil
}
