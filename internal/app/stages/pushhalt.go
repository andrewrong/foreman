package stages

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// PushHalts keeps the D-050 push-halt flag of one project in global.db.
type PushHalts struct {
	DB      *sqlite.DB
	Project string
	Clock   clock.Clock
}

func (p PushHalts) LoadHalt(ctx context.Context) (integrate.HaltInfo, bool, error) {
	var h integrate.HaltInfo
	err := p.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT branch, before_sha, after_sha FROM push_halt WHERE project = ?`, p.Project).
			Scan(&h.Branch, &h.Before, &h.After)
	})
	if err == sql.ErrNoRows {
		return h, false, nil
	}
	return h, err == nil, err
}

func (p PushHalts) SaveHalt(ctx context.Context, h integrate.HaltInfo) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO push_halt (project, branch, before_sha, after_sha, halted_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (project) DO NOTHING`, p.Project, h.Branch, h.Before, h.After, p.Clock.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
		return err
	})
}

func (p PushHalts) ClearHalt(ctx context.Context) error {
	return p.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM push_halt WHERE project = ?`, p.Project)
		return err
	})
}
