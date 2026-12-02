package app

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// The run record of finished requirements (D-194). The records and the owner's
// traces are written by the program; the model that proposes about anomalies
// is a runrecord.Noter the composition root may set with SetRunNoter, and
// without one only the records are written.

// newRunRecorder builds the recorder of a daemon. Its day and "yesterday"
// follow the notification time zone, like the digest's.
func newRunRecorder(stores *sqlite.Stores, cfg Config) *runrecord.Recorder {
	loc := time.UTC
	if tz := cfg.Notify.Timezone; tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	return &runrecord.Recorder{DB: stores.Work, Clock: cfg.Clock, Loc: loc, Logf: cfg.Logf}
}

// SetRunNoter sets the model that writes the proposals about anomalies.
func (a *App) SetRunNoter(n runrecord.Noter) {
	if a.records != nil {
		a.records.Noter = n
	}
}

// tickRunRecords writes the records of the requirements that finished since
// the last round. A failure is logged and never stops the loop.
func (a *App) tickRunRecords(ctx context.Context) {
	if a.records == nil {
		return
	}
	if _, err := a.records.Sweep(ctx); err != nil && a.log != nil {
		a.log.Warn("run records: " + err.Error())
	}
}

// traceOwner leaves the trace of an owner action once the transition it asked
// for succeeded; a failed write is logged, never turned into a failed command.
func (a *App) traceOwner(ctx context.Context, req, kind, detail string) {
	if a.records == nil {
		return
	}
	if err := runrecord.RecordAction(ctx, a.records.DB, a.records.Clock, req, kind, detail); err != nil && a.log != nil {
		a.log.Warn("owner action trace: " + err.Error())
	}
}
