package sqlx

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// queryCanceled is the postgres error code statement_timeout raises.
const queryCanceled = "57014"

func runPostgres(ctx context.Context, spec Spec, stmt string) (Result, error) {
	cfg, err := pgx.ParseConfig(spec.DSN)
	if err != nil {
		return Result{}, errors.New("invalid postgres dsn")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return Result{}, mapPG(ctx, err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	pg := conn.PgConn()
	if spec.ReadOnly {
		setup := []string{"BEGIN READ ONLY", fmt.Sprintf("SET LOCAL statement_timeout = %d", spec.Timeout/time.Millisecond)}
		for _, s := range setup {
			if _, err := pg.Exec(ctx, s).ReadAll(); err != nil {
				return Result{}, mapPG(ctx, err)
			}
		}
		defer func() {
			rb, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second) // real-clock: bounds the cleanup ROLLBACK on a real connection
			defer cancel()
			_, _ = pg.Exec(rb, "ROLLBACK").ReadAll()
		}()
	}
	res, err := readPG(pg.Exec(ctx, stmt), spec.MaxRows)
	return res, mapPG(ctx, err)
}

func readPG(mrr *pgconn.MultiResultReader, maxRows int) (Result, error) {
	var out Result
	for mrr.NextResult() {
		rr := mrr.ResultReader()
		for _, fd := range rr.FieldDescriptions() {
			out.Columns = append(out.Columns, fd.Name)
		}
		for rr.NextRow() {
			if maxRows > 0 && len(out.Rows) >= maxRows {
				out.Truncated = true
				continue
			}
			vals := rr.Values()
			row := make([]string, len(vals))
			for i, v := range vals {
				if v == nil {
					row[i] = "NULL"
				} else {
					row[i] = string(v)
				}
			}
			out.Rows = append(out.Rows, row)
		}
		tag, err := rr.Close()
		if err != nil {
			_ = mrr.Close()
			return Result{}, err
		}
		if len(out.Columns) == 0 {
			out.Affected = tag.RowsAffected()
		}
	}
	if err := mrr.Close(); err != nil {
		return Result{}, err
	}
	return out, nil
}

func mapPG(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == queryCanceled || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	return err
}
