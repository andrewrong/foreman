package sqlx

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	_ "modernc.org/sqlite" // sqlite driver
)

func sqliteDSN(spec Spec) string {
	u := url.URL{Scheme: "file", Path: spec.Path}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	if spec.ReadOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func runSQLite(ctx context.Context, spec Spec, stmt string, info stmtInfo) (Result, error) {
	db, err := sql.Open("sqlite", sqliteDSN(spec))
	if err != nil {
		return Result{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if !info.returns {
		res, err := db.ExecContext(ctx, stmt)
		if err != nil {
			return Result{}, mapCtx(ctx, err)
		}
		n, _ := res.RowsAffected()
		return Result{Affected: n}, nil
	}
	rows, err := db.QueryContext(ctx, stmt)
	if err != nil {
		return Result{}, mapCtx(ctx, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return Result{}, err
	}
	out := Result{Columns: cols}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if spec.MaxRows > 0 && len(out.Rows) >= spec.MaxRows {
			out.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Result{}, err
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = cell(v)
		}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return Result{}, mapCtx(ctx, err)
	}
	return out, nil
}

func mapCtx(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	return err
}
