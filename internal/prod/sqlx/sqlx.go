// Package sqlx runs one SQL statement against a production database for the
// foreman prod broker (D-335, D-336). Read-only access is enforced twice: the
// statement must be a single SELECT or WITH, and the database session itself is
// read-only (sqlite mode=ro plus query_only, postgres BEGIN READ ONLY).
package sqlx

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrRejected means the statement was refused before it reached the database.
	ErrRejected = errors.New("statement rejected")
	// ErrTimeout means the statement ran past the configured timeout.
	ErrTimeout = errors.New("statement timed out")
)

// Spec says where and how to run a statement.
type Spec struct {
	Kind     string // sqlite | postgres
	Path     string // sqlite file
	DSN      string // postgres connection string
	ReadOnly bool
	Timeout  time.Duration
	MaxRows  int
}

// Result is what the statement returned; every cell is text.
type Result struct {
	Columns   []string
	Rows      [][]string
	Affected  int64 // rows changed by a statement that returns no columns
	Truncated bool  // more rows existed than MaxRows
}

// Run executes stmt as spec describes.
func Run(ctx context.Context, spec Spec, stmt string) (Result, error) {
	info, err := inspect(stmt)
	if err != nil {
		return Result{}, err
	}
	if spec.ReadOnly && !info.readQuery {
		return Result{}, fmt.Errorf("%w: a read-only database accepts one SELECT or WITH statement", ErrRejected)
	}
	if spec.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, spec.Timeout) // real-clock: bounds a real database call
		defer cancel()
	}
	switch spec.Kind {
	case "sqlite":
		return runSQLite(ctx, spec, stmt, info)
	case "postgres":
		return runPostgres(ctx, spec, stmt)
	}
	return Result{}, fmt.Errorf("%w: unsupported database kind %q", ErrRejected, spec.Kind)
}

func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Sprint(v)
}
