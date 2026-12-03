package fx

import (
	"context"
	"database/sql"
)

// AddCost adds usd to the requirement's cost of role (D-223 cost cap). The
// cost is bookkeeping, not an event: it never moves the machine, so it skips
// Decide and the invariants and only rewrites the document.
func AddCost(ctx context.Context, tx *sql.Tx, reqID, role string, usd float64) error {
	if usd <= 0 {
		return nil
	}
	m, err := Load(ctx, tx, reqID)
	if err != nil {
		return err
	}
	if m.CostByRole == nil {
		m.CostByRole = map[string]float64{}
	}
	m.CostByRole[role] += usd
	return save(ctx, tx, reqID, m, true)
}
