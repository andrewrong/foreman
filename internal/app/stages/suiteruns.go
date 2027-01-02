package stages

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/ops/cpubudget"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// suitePassFor is how long a pass counts: what changes outside the tree and the
// configuration (a system tool, a service) is seen within a day (D-731).
const suitePassFor = 24 * time.Hour

// SuiteRuns implements suite.Runs over global.db meta and one flock slot under
// the foreman home.
type SuiteRuns struct {
	// Mirror and Integ read what a CI proof is made of (D-732); nil: no proof.
	Mirror *session.Mirror
	Integ  *integrate.Dir
	// Rows are the project's [[ci]] rows in force; nil: none.
	Rows func() []schema.CICheck

	db              *sqlite.DB
	project, config string
	clock           clock.Clock
	logf            func(string, ...any)
	slot            *cpubudget.Budget
}

type suitePass struct {
	Run string `json:"run"`
	At  string `json:"at"`
}

// NewSuiteRuns is the suite records of project; config is everything of its
// settings and sandbox a pass depends on.
func NewSuiteRuns(db *sqlite.DB, home, project string, clk clock.Clock, logf func(string, ...any), config ...any) *SuiteRuns {
	if clk == nil {
		clk = clock.Real()
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	raw, _ := json.Marshal(config) // map keys are sorted: the same settings give the same identity
	sum := sha256.Sum256(raw)
	return &SuiteRuns{db: db, project: project, config: hex.EncodeToString(sum[:8]), clock: clk, logf: logf,
		// One slot of one: the FIFO flock queue of foreman cpu, whatever the load.
		slot: &cpubudget.Budget{Dir: filepath.Join(home, "run", "suite-slot"), Clock: clk,
			Cores: func() int { return 1 }, Load: func() float64 { return 0 },
			Config: cpubudget.Config{Floor: 1, MediumSlots: 1, HeavySlots: 1, MaxWait: cpubudget.MaxWait}}}
}

// Slot waits for the host's one full-suite slot.
func (s *SuiteRuns) Slot(ctx context.Context) (func(), error) {
	lease, err := s.slot.Acquire(ctx, 1)
	if err != nil {
		return nil, err
	}
	return lease.Release, nil
}

func (s *SuiteRuns) prefix(tree string) string { return "suitepass/" + s.project + "/" + tree + "/" }

// Passed reads the pass of key on tree under these settings.
func (s *SuiteRuns) Passed(ctx context.Context, tree, key string) (string, bool) {
	var raw string
	var p suitePass
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, s.prefix(tree)+s.config+key).Scan(&raw)
	})
	if err != nil || json.Unmarshal([]byte(raw), &p) != nil {
		return "", false
	}
	at, err := time.Parse(time.RFC3339, p.At)
	if err != nil || s.clock.Now().Sub(at) >= suitePassFor {
		return "", false
	}
	by := fmt.Sprintf("run %s（%s）", p.Run, p.At)
	s.logf("suite: project=%s tree=%s passed in %s, not run again", s.project, tree, by)
	return by, true
}

// Record keeps a pass of foreman's own run and drops the expired ones.
func (s *SuiteRuns) Record(ctx context.Context, tree, key, runID string) {
	now := s.clock.Now().UTC()
	raw, _ := json.Marshal(suitePass{Run: runID, At: now.Format(time.RFC3339)})
	s.write(ctx, `DELETE FROM meta WHERE key >= 'suitepass/' AND key < 'suitepass0' AND json_extract(value, '$.at') <= ?`,
		now.Add(-suitePassFor).Format(time.RFC3339))
	s.write(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		s.prefix(tree)+s.config+key, string(raw))
}

// Forget drops every pass of tree.
func (s *SuiteRuns) Forget(ctx context.Context, tree string) {
	from := s.prefix(tree)
	s.write(ctx, `DELETE FROM meta WHERE key >= ? AND key < ?`, from, from[:len(from)-1]+"0") // '0' follows '/'
}

// write logs a failed statement: a record that is not kept only means a rerun.
func (s *SuiteRuns) write(ctx context.Context, query string, args ...any) {
	if err := s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	}); err != nil {
		s.logf("suite: project=%s record not written: %v", s.project, err)
	}
}
