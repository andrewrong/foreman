package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/prod/audit"
	"github.com/andrewrong/foreman/internal/prod/sqlx"
)

const defaultSQLTimeout = 10 * time.Second

func (b *Broker) database(p *schema.Project, name string) (schema.Database, bool) {
	for _, db := range p.Databases {
		if db.Name == name && name != "" {
			return db, true
		}
	}
	return schema.Database{}, false
}

// sql runs one statement on a declared database (PR-8). Only the database's
// declared access decides whether it may write (D-648).
func (b *Broker) sql(ctx context.Context, p *schema.Project, r Request) (outcome, error) {
	db, ok := b.database(p, r.Target)
	if !ok {
		return outcome{}, &Denied{"unknown-database", "not a declared database: " + r.Target}
	}
	out := outcome{access: access(db)}
	if m, err := privguard.NewMasker(b.ownValues(p)); err == nil {
		redacted, _ := m.Mask(r.Stmt)
		out.digest = audit.SQLDigest(redacted)
	}
	spec, err := b.sqlSpec(p, db, out.access == "ro")
	if err != nil {
		return out, err
	}
	res, err := b.SQL(ctx, spec, r.Stmt)
	if err != nil {
		return out, err
	}
	out.rows, out.trunc = len(res.Rows), res.Truncated
	out.text = formatResult(res)
	return out, nil
}

func (b *Broker) sqlSpec(p *schema.Project, db schema.Database, ro bool) (sqlx.Spec, error) {
	spec := sqlx.Spec{Kind: db.Kind, Path: db.Path, ReadOnly: ro, MaxRows: linesMax(p), Timeout: time.Duration(p.Prod.SQLTimeout)}
	if spec.Timeout <= 0 {
		spec.Timeout = defaultSQLTimeout
	}
	switch db.Kind {
	case "sqlite":
	case "postgres":
		if db.DSNFrom == nil {
			return spec, errors.New("the database declares no dsn_from")
		}
		s, err := b.Secrets.ReadEnvKey(db.DSNFrom.Dir, db.DSNFrom.File, db.DSNFrom.Key)
		if err != nil {
			return spec, errors.New("the database DSN cannot be read: " + err.Error())
		}
		spec.DSN = s.Reveal()
	default:
		return spec, fmt.Errorf("database kind %q is not supported", db.Kind)
	}
	return spec, nil
}

func formatResult(res sqlx.Result) string {
	if len(res.Columns) == 0 {
		return fmt.Sprintf("OK, %d rows affected", res.Affected)
	}
	lines := []string{strings.Join(res.Columns, "\t")}
	for _, row := range res.Rows {
		lines = append(lines, strings.Join(row, "\t"))
	}
	if res.Truncated {
		lines = append(lines, fmt.Sprintf("... truncated: only the first %d rows are shown", len(res.Rows)))
	}
	return strings.Join(lines, "\n")
}
