package app

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/ops/window"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// TickCheckouts moves the owner's project directories forward to origin (D-565)
// when the number of merged pull requests changed, at daemon start and every
// window.CheckoutEvery. The rule itself lives in window.SyncCheckouts.
func (a *App) TickCheckouts(ctx context.Context, cfg Config) {
	if a.Stores == nil {
		return
	}
	var merged int
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pull_requests WHERE state = 'merged'`).Scan(&merged)
	})
	if err == nil {
		a.checkouts.Tick(ctx, window.Env{Home: cfg.Home, Fetch: wsgit.GitHubFetcher(cfg.Home, cfg.GitHubToken)}, merged, cfg.Clock.Now(), cfg.Logf)
	}
}
