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
	"sync"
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

// Repairs submits the repair requirement of failing tests on the default
// branch, at most one open per project (D-321).
type Repairs struct {
	DB    *sqlite.DB
	Work  *sqlite.DB // requirements live here (D-321: is the repair still open)
	Clock clock.Clock
	// sched is the scheduler, set once the app is wired (the stages are built
	// before it).
	Sched func() *sched.Scheduler
	Logf  func(format string, args ...any)

	mu sync.Mutex // one failure event at a time (D-321)
}

// repairRecord is what meta keeps per signature: the requirement made for it (empty when
// the failure was only recorded because a repair was already open).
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

// repairDraft is the size s requirement for the failing tests of one failure
// event (D-321): all packages in one goal, grouped by package, and one
// acceptance whose command runs them all.
func repairDraft(fs []stagecheck.PkgFailure) model.Draft {
	var pkgs, tests, groups []string
	for _, f := range fs {
		pkgs = append(pkgs, f.Pkg)
		tests = append(tests, f.Tests...)
		groups = append(groups, f.Pkg+": "+strings.Join(f.Tests, ", "))
	}
	title := fmt.Sprintf("修复主干上失败的测试（%d 个包）: %s", len(pkgs), strings.Join(groups, "; "))
	if len(fs) == 1 {
		title = "修复主干上失败的测试 " + groups[0]
	}
	if r := []rune(title); len(r) > 80 {
		title = string(r[:79]) + "…"
	}
	run := fmt.Sprintf("go test -run '%s' %s", stagecheck.RunPattern(slices.Compact(slices.Sorted(slices.Values(tests)))), strings.Join(pkgs, " "))
	return model.Draft{SchemaVersion: 1, Size: model.SizeS, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Priority: string(model.P0), // D-187: a red default branch outranks all new work
		Spec: model.Spec{
			Title:  title,
			Goal:   fitList("The default branch fails these tests, grouped by package: ", groups, ". Make them pass without weakening them.", 500),
			Change: pkgs,
			Outcome: []model.Acceptance{{ID: "A1", EARS: fmt.Sprintf("系统应当使以下包的失败测试通过：%s", strings.Join(groups, "；")),
				Verify: model.VerifyTest, VerifyDetail: run, SandboxOK: true}},
		},
		SingleStep: &model.SingleStep{Goal: fitList("Fix the failing tests, grouped by package: ", groups, ".", 300), Acceptance: []string{"A1"}, Touches: pkgs}}
}

// fitList is head + items joined + tail within max runes (the limits of E-SPEC.goal
// and E-STEP.goal); items that do not fit are replaced by a count, the full list
// stays in the acceptance.
func fitList(head string, items []string, tail string, max int) string {
	const more = " ... and 999 more (see A1)" // reserve
	n := len([]rune(head + tail + more))
	var kept []string
	for _, it := range items {
		if n+len([]rune(it))+2 > max {
			break
		}
		kept = append(kept, it)
		n += len([]rune(it)) + 2
	}
	out := head + strings.Join(kept, "; ")
	if len(kept) < len(items) {
		out += fmt.Sprintf(" ... and %d more (see A1)", len(items)-len(kept))
	}
	return out + tail
}

// Report records failing tests that are on the default branch and, when the
// project has no open repair requirement, submits ONE repair requirement for
// all of them (D-321). step is the step whose check found them, "" for a
// health check. It returns false when step is itself the repair of one of
// them (it must make them pass, not be excused for them).
func (r *Repairs) Report(ctx context.Context, project, step string, fs []stagecheck.PkgFailure) (excuse bool) {
	if len(fs) == 0 {
		return true
	}
	fs = slices.Clone(fs)
	slices.SortFunc(fs, func(a, b stagecheck.PkgFailure) int { return strings.Compare(a.Pkg, b.Pkg) })
	r.mu.Lock()
	defer r.mu.Unlock()
	recs := r.records(ctx, project)
	excuse = true
	req, _, _ := strings.Cut(step, "/")
	for _, f := range fs {
		if rec := recs[repairKey(project, failureSignature(f))]; step != "" && rec.Req != "" && req == rec.Req {
			excuse = false
		}
	}
	// Open repair: only record. A record without requirement is never "open", so
	// it cannot block a later repair once the open one is closed.
	for _, rec := range recs {
		if rec.Req != "" && r.isOpen(ctx, rec.Req) {
			for _, f := range fs {
				r.putRecord(ctx, project, f, repairRecord{At: r.Clock.Now().UTC().Format(time.RFC3339)}, false)
			}
			return excuse
		}
	}
	id, err := r.submit(ctx, project, fs)
	if err != nil {
		r.Logf("failure routing: repair of %d packages: %v", len(fs), err)
		return excuse
	}
	rec := repairRecord{Req: id, At: r.Clock.Now().UTC().Format(time.RFC3339)}
	for _, f := range fs {
		r.putRecord(ctx, project, f, rec, true)
	}
	return excuse
}

// records are the signature records of project by meta key.
func (r *Repairs) records(ctx context.Context, project string) map[string]repairRecord {
	out := map[string]repairRecord{}
	prefix := repairKey(project, "")
	err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT key, value FROM meta WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			var rec repairRecord
			_ = json.Unmarshal([]byte(v), &rec)
			out[k] = rec
		}
		return rows.Err()
	})
	if err != nil {
		r.Logf("failure routing: read repair records: %v", err)
	}
	return out
}

// isOpen says whether requirement id is a repair that is still being worked:
// it exists, is not dropped and is not merged (D-321).
func (r *Repairs) isOpen(ctx context.Context, id string) (open bool) {
	err := r.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM requirements r WHERE r.id = ?
			AND COALESCE(r.dropped_reason, '') = ''
			AND NOT (EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id) AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'))
			AND NOT (r.flow = 'blueprint' AND COALESCE(json_extract(r.bp, '$.state'), '') IN ('done', 'dropped', 'rejected')))`, id).Scan(&open)
	})
	if err != nil {
		r.Logf("failure routing: is %s open: %v", id, err)
		return true // unknown: do not pile up another repair
	}
	return open
}

func (r *Repairs) putRecord(ctx context.Context, project string, f stagecheck.PkgFailure, rec repairRecord, overwrite bool) {
	b, _ := json.Marshal(rec)
	q := `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`
	if overwrite {
		q = `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`
	}
	if err := r.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, q, repairKey(project, failureSignature(f)), string(b))
		return err
	}); err != nil {
		r.Logf("failure routing: record %s: %v", f.Pkg, err)
	}
}

// submit puts the repair requirement of fs through the scheduler's submit path
// (the inbox's: validate, number, store). The records are written after it, under
// r.mu, so one failure event makes at most one requirement.
func (r *Repairs) submit(ctx context.Context, project string, fs []stagecheck.PkgFailure) (string, error) {
	s := r.Sched()
	if s == nil {
		return "", fmt.Errorf("scheduler not ready")
	}
	id, problems, err := s.Drafts().SubmitProgram(ctx, project, repairDraft(fs))
	if err == nil && len(problems) > 0 {
		err = fmt.Errorf("repair draft rejected: %s", strings.Join(problems, "; "))
	}
	return id, err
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
