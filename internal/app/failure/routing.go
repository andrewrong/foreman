package failure

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Failure routing (D-105): who handles which kind of failure. The check stage
// and the health check only classify; this file is where the handlers are: the
// foreman issue log, and the repair requirement for tests that fail on the
// default branch.

// repairs submits the repair requirement of failing tests on the default
// branch, once per failure signature, through the scheduler's submit path (the
// inbox's: validate, number, store).
type Repairs struct {
	DB    *sqlite.DB
	Clock clock.Clock
	// sched is the scheduler, set once the app is wired (the stages are built
	// before it).
	Sched func() *sched.Scheduler
	Logf  func(format string, args ...any)
}

// repairRecord is what meta keeps per signature: the requirement made for it.
type repairRecord struct {
	Req string `json:"req"`
	At  string `json:"at"`
}

func repairKey(project, sig string) string { return "repair/" + project + "/" + sig }

// failureSignature identifies a set of failing tests of one package.
func failureSignature(f stagecheck.PkgFailure) string {
	tests := slices.Clone(f.Tests)
	slices.Sort(tests)
	sum := sha256.Sum256([]byte(f.Pkg + "\x00" + strings.Join(tests, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// repairDraft is the size s requirement for failing tests of a package: one
// build step whose outcome is that the tests pass.
func repairDraft(f stagecheck.PkgFailure) model.Draft {
	list := strings.Join(f.Tests, ", ")
	title := fmt.Sprintf("修复主干上失败的测试 %s: %s", f.Pkg, list)
	if r := []rune(title); len(r) > 80 {
		title = string(r[:79]) + "…"
	}
	run := fmt.Sprintf("go test -run '%s' %s", stagecheck.RunPattern(f.Tests), f.Pkg)
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Priority: string(model.P0), // D-187: a red default branch outranks all new work
		Spec: model.Spec{
			Title:  title,
			Goal:   fmt.Sprintf("The default branch fails these tests of %s: %s. Make them pass without weakening them.", f.Pkg, list),
			Change: []string{f.Pkg},
			Outcome: []model.Acceptance{{ID: "A1", EARS: fmt.Sprintf("系统应当使 %s 的测试 %s 通过", f.Pkg, list),
				Verify: model.VerifyTest, VerifyDetail: run, SandboxOK: true}},
		},
		SingleStep: &model.SingleStep{Goal: fmt.Sprintf("Fix the failing tests %s in %s", list, f.Pkg), Acceptance: []string{"A1"}, Touches: []string{f.Pkg}}}
}

// Report records failing tests that are on the default branch and submits a
// repair requirement for each package whose signature has none yet. step is
// the step whose check found them, "" for a health check. It returns false
// when step is itself the repair of one of them (it must make them pass, not
// be excused for them).
func (r *Repairs) Report(ctx context.Context, project, step string, fs []stagecheck.PkgFailure) (excuse bool) {
	excuse = true
	for _, f := range fs {
		rec, err := r.claim(ctx, project, f)
		if err != nil {
			r.Logf("failure routing: repair of %s %v: %v", f.Pkg, f.Tests, err)
			continue
		}
		if req, _, _ := strings.Cut(step, "/"); step != "" && req == rec.Req {
			excuse = false
		}
	}
	return excuse
}

// claim returns the record of f's signature, submitting the requirement and
// writing the record first when there is none. The record is written before
// the submit, so a crash between them loses a repair rather than doubling it;
// a failed submit takes the record back.
func (r *Repairs) claim(ctx context.Context, project string, f stagecheck.PkgFailure) (repairRecord, error) {
	key := repairKey(project, failureSignature(f))
	s := r.Sched()
	if s == nil {
		return repairRecord{}, fmt.Errorf("scheduler not ready")
	}
	rec := repairRecord{At: r.Clock.Now().UTC().Format(time.RFC3339)}
	b, _ := json.Marshal(rec)
	var won bool
	err := r.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, key, string(b))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		won = n == 1
		return err
	})
	if err != nil {
		return rec, err
	}
	if !won { // made before (or by a concurrent check): the record names the requirement
		var raw string
		err := r.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
		})
		_ = json.Unmarshal([]byte(raw), &rec)
		return rec, err
	}
	id, problems, err := s.Drafts().SubmitProgram(ctx, project, repairDraft(f))
	if err == nil && len(problems) > 0 {
		err = fmt.Errorf("repair draft rejected: %s", strings.Join(problems, "; "))
	}
	if err != nil {
		_ = r.DB.Write(ctx, func(tx *sql.Tx) error {
			_, derr := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, key)
			return derr
		})
		return rec, err
	}
	rec.Req = id
	b, _ = json.Marshal(rec)
	err = r.DB.Write(ctx, func(tx *sql.Tx) error {
		_, uerr := tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ?`, string(b), key)
		return uerr
	})
	return rec, err
}

// Routing is stagecheck.Routing of one project.
type Routing struct {
	Project string
	// Healthy says whether sha is a head the health check passed; nil: never.
	Healthy func(sha string) bool
	Issues  *IssueLog
	Repairs *Repairs
	// OnEnv is told of every environment-class failure (D-110 1); nil in tests.
	OnEnv func()
}

func (r Routing) Issue(is stagecheck.Issue) {
	if r.OnEnv != nil {
		r.OnEnv()
	}
	_ = r.Issues.Add(IssueEntry{Project: r.Project, Where: is.Step, Class: ClassEnv, Command: strings.Join(is.Command, " "),
		Head: is.Head, Reason: is.Signature, Log: LogLines(is.Log)})
}

func (r Routing) BaseHealthy(sha string) bool { return r.Healthy != nil && r.Healthy(sha) }

func (r Routing) MainFailed(ctx context.Context, f stagecheck.MainFailure) bool {
	return r.Repairs.Report(ctx, r.Project, f.Step, f.Failures)
}

// LogfOr is logf, or a function that drops everything when logf is nil.
func LogfOr(logf func(string, ...any)) func(string, ...any) {
	if logf == nil {
		return func(string, ...any) {}
	}
	return logf
}
