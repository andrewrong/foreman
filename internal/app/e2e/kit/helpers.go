package kit

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func InsertAcceptanceCommandReq(t *testing.T, a *app.App, command string) {
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyCommand, VerifyDetail: command, SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

// cancelWorld is a blueprint world whose L1 never finishes, so the requirement
// reaches ci_wait with a pull request open.
func CancelWorld(t *testing.T) (*app.App, *clock.Fake, *FakeGitHub) {
	t.Helper()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	gh.Pending = true
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk, gh
}

func Notices(t *testing.T, a *app.App, kind string) (n int, msg string) {
	t.Helper()
	Query(t, a, `SELECT count(*), COALESCE(max(message), '') FROM notify_queue WHERE req_id = 'R-m1' AND kind = '`+kind+`'`, &n, &msg)
	return n, msg
}

func WorldPipeline(t *testing.T, q *ScriptQueue, p *schema.Pipeline) (*app.App, *clock.Fake) {
	cfg, clk := PipelineConfig(t, q, p)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk
}

func PipelineConfig(t *testing.T, q *ScriptQueue, p *schema.Pipeline) (app.Config, *clock.Fake) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns, cfg.Pipeline = q.Pick, 50, p
	return cfg, clk
}

func SubmitUnflowed(t *testing.T, a *app.App) string {
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := a.Engine.SubmitRequirement(context.Background(), a.Stores.Work, req, nil); err != nil {
		if errors.Is(err, state.ErrLegacyFlow) {
			return "refused"
		}
		t.Fatal(err)
	}
	var flow string
	Query(t, a, `SELECT flow FROM requirements WHERE id = '`+ReqID+`'`, &flow)
	return flow
}

const DefectReason = "A1 verify command cannot pass as written"

// defectScript is a session that ends with status ok and a foreman_defect (the
// result of the live R-optdesk-81 coder).
func DefectScript(role, extra string) scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"` + role + `","status":"ok",` + extra +
			`"foreman_defect":{"reason":"` + DefectReason + `","evidence":"go test exits 1 before any test runs"}}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 50, Output: 5, Text: "done"}},
	}}
}

// assertDefectHandoff checks what the owner and the run record get: the run of
// role ended (not running for ever), the notice and the open ask carry the
// session's reason.
func AssertDefectHandoff(t *testing.T, a *app.App, role string) {
	t.Helper()
	var open int
	Query(t, a, `SELECT count(*) FROM runs WHERE req_id = 'R-m1' AND status IN ('pending', 'running')`, &open)
	if open != 0 {
		t.Errorf("%d runs still open after the hand-off", open)
	}
	var outcome, note string
	Query(t, a, `SELECT COALESCE(outcome, ''), COALESCE(note, '') FROM runs WHERE req_id = 'R-m1' AND role = '`+role+`' ORDER BY length(id) DESC, id DESC LIMIT 1`, &outcome, &note)
	if outcome == "" || !strings.Contains(note, DefectReason) {
		t.Errorf("%s run outcome %q note %q: want it ended with the reason", role, outcome, note)
	}
	var msg, ask string
	Query(t, a, `SELECT message FROM notify_queue WHERE req_id = 'R-m1' AND kind = 'handoff'`, &msg)
	Query(t, a, `SELECT what FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &ask)
	for what, text := range map[string]string{"notice": msg, "ask": ask} {
		if !strings.Contains(text, DefectReason) {
			t.Errorf("the hand-off %s lacks the reason %q:\n%s", what, DefectReason, text)
		}
	}
}

// handOffOnFault runs a requirement into coding, takes the remote away and
// ticks until foreman gives up.
func HandOffOnFault(t *testing.T, q *ScriptQueue) (*Fixture, *app.App, *clock.Fake, app.Config) {
	t.Helper()
	q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
	f, a, clk, cfg := WorldTuned(t, q, func(c *app.Config) { c.Release = "v1" })
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 10, "coding")
	BreakRemote(t, f)
	TickToHandoff(t, a, clk)
	return f, a, clk, cfg
}

func BreakRemote(t *testing.T, f *Fixture) {
	t.Helper()
	if err := os.Rename(f.Remote, f.Remote+".away"); err != nil {
		t.Fatal(err)
	}
}

func Back(t *testing.T, f *Fixture) {
	t.Helper()
	if err := os.Rename(f.Remote+".away", f.Remote); err != nil {
		t.Fatal(err)
	}
}

func TickToHandoff(t *testing.T, a *app.App, clk *clock.Fake) {
	t.Helper()
	for i := 0; i < 40 && BpField(t, a, "$.state") != "handed_off"; i++ {
		clk.Advance(31 * time.Minute)
		_, _ = a.Sched.Tick(context.Background())
		a.Sched.WaitSessions()
	}
	if got := BpField(t, a, "$.state"); got != "handed_off" {
		t.Fatalf("state %q, want handed_off", got)
	}
}

// restart closes the daemon and composes it again as the given release.
func Restart(t *testing.T, a *app.App, cfg *app.Config, release string) *app.App {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Ledger, cfg.Release = ledger.New(), release
	b, err := app.Compose(context.Background(), *cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// failStage is one stage of the blueprint flow that is made to fail until the
// requirement is handed off (D-250). The scripts after the failures are the
// retry's: they only run when the owner taps retry.
type FailStage struct {
	Name string
	// reason is a fragment of the raw failure the owner must read in the ask and the notice.
	Reason string
	// resumedRole is the role whose session the retry resumes; its brief must carry carry.
	ResumedRole api.Role
	Section     string
	Carry       string
	Setup       func(q *ScriptQueue)
}

func FailStages() []FailStage {
	return []FailStage{
		{Name: "coding", Reason: "bad Sum", ResumedRole: api.RoleCoder, Section: "Previous failure", Carry: "bad Sum",
			Setup: func(q *ScriptQueue) {
				q.Push(api.RoleCoder, CoderCommits("first try", map[string]string{"sum_test.go": SumTst, "sum.go": "package sum\n\nfunc Sum(a, b int) int { return a - b }\n"}))
				second := CoderCommits("second try", map[string]string{"sum.go": "package sum\n\nfunc Sum(a, b int) int { return a * b }\n"})
				second.NeedFresh = true // every repair round starts a new session (D-301)
				q.Push(api.RoleCoder, second)
				fix := CoderCommits("third try", map[string]string{"sum.go": SumGo})
				fix.NeedFresh = true // every repair round starts a new session (D-301)
				q.Push(api.RoleCoder, fix)
			}},
		{Name: "reviewing", Reason: "third problem", ResumedRole: api.RoleCoder, Section: "Open findings", Carry: "third problem",
			Setup: func(q *ScriptQueue) {
				q.Push(api.RoleCoder, CoderCommits("implement Sum", OkFiles()))
				for i, p := range []string{"first problem", "second problem", "third problem"} {
					q.Push(api.RoleReviewer, ReviewerSays("changes", "sum.go", 3, p))
					if i < 2 {
						fix := CoderCommits("fix "+p, map[string]string{"sum.go": SumGo + strings.Repeat("// fix\n", i+1)})
						fix.NeedFresh = true // every repair round starts a new session (D-301)
						q.Push(api.RoleCoder, fix)
					}
				}
				fix := CoderCommits("fix third", map[string]string{"sum.go": SumGo + "// fixed\n"})
				fix.NeedFresh = true // every repair round starts a new session (D-301)
				q.Push(api.RoleCoder, fix)
				q.Push(api.RoleReviewer, ReviewerSays("approve", "sum.go", 3))
			}},
	}
}

// handedOffWorld drives a requirement whose stage fails until the hand-off.
func HandedOffWorld(t *testing.T, fs FailStage) (a *app.App, clk *clock.Fake, q *ScriptQueue, contexts map[string]string, drive func(want string)) {
	t.Helper()
	q = NewScriptQueue(t)
	fs.Setup(q)
	f, a, clk, _ := WorldWith(t, q, 0)
	InsertBlueprintReq(t, a)
	contexts = map[string]string{}
	drive = func(want string) { DriveBlueprint(t, a, clk, 300, want, CollectContexts(f, contexts)) }
	drive("handed_off")
	return a, clk, q, contexts, drive
}

func TapHandoff(t *testing.T, a *app.App, opt string) {
	t.Helper()
	var id string
	Query(t, a, `SELECT id FROM asks WHERE req_id = 'R-m1' AND status = 'open'`, &id)
	an := ask.Answerer{Store: ask.Store{DB: a.Stores.Work}, Deliver: func(ctx context.Context, req, askID, o string) error {
		return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, o)
	}}
	if res, err := an.Answer(context.Background(), id, opt); err != nil || res.Stale {
		t.Fatalf("tap %s: %+v, %v", opt, res, err)
	}
}

// flowWorld composes the daemon with the blueprint as the default flow (D-233),
// so a requirement submitted without a flow takes it the way a Telegram draft does.
func FlowWorld(t *testing.T, q *ScriptQueue) (*Fixture, *app.App, *clock.Fake) {
	t.Helper()
	f, a, clk, _ := FlowWorldGh(t, q)
	return f, a, clk
}

// flowWorldGh is flowWorld with the fake GitHub.
func FlowWorldGh(t *testing.T, q *ScriptQueue) (*Fixture, *app.App, *clock.Fake, *FakeGitHub) {
	t.Helper()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, 50
	cfg.Pipeline = &schema.Pipeline{DefaultFlow: "blueprint", SessionResume: true}
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk, gh
}

// trackStates is an afterTick hook that appends the machine state whenever it changes.
func TrackStates(t *testing.T, a *app.App, seq *[]string) func() {
	return func() {
		var st string
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
		if len(*seq) == 0 || (*seq)[len(*seq)-1] != st {
			*seq = append(*seq, st)
		}
	}
}

// nthRun is the id of the n-th (0-based) run of a role.
func NthRun(t *testing.T, a *app.App, role api.Role, n int) string {
	t.Helper()
	var id string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = '`+string(role)+`' ORDER BY length(id), id LIMIT 1 OFFSET `+string(rune('0'+n)), &id)
	return id
}

func WantAll(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

// runNote is the note of the runs of role that ended with outcome.
func RunNote(t *testing.T, a *app.App, role, outcome string) (note string, n int) {
	t.Helper()
	Query(t, a, `SELECT count(*), COALESCE(max(note), '') FROM runs WHERE req_id = 'R-m1' AND role = '`+role+`' AND outcome = '`+outcome+`'`, &n, &note)
	return
}

type LockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *LockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *LockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// worldTuned is worldWith with the config adjusted before the app is composed.
func WorldTuned(t *testing.T, q *ScriptQueue, tune func(*app.Config)) (*Fixture, *app.App, *clock.Fake, app.Config) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	cfg.ScriptFor = q.Pick
	tune(&cfg)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk, cfg
}

func BpTick(t *testing.T, a *app.App, clk *clock.Fake, wait bool) error {
	t.Helper()
	clk.Advance(5 * time.Second)
	_, err := a.Sched.Tick(context.Background())
	if wait {
		a.Sched.WaitSessions()
	}
	return err
}

// waitSessionsOrLaunch returns when every session has ended or the launch
// channel is closed, whichever is first; the session goroutine it leaves behind
// ends with the app.
func WaitSessionsOrLaunch(a *app.App, launched <-chan struct{}) {
	done := make(chan struct{})
	go func() { a.Sched.WaitSessions(); close(done) }()
	select {
	case <-done:
	case <-launched:
	}
}

func CoderRuns(t *testing.T, a *app.App) (n int, statuses string) {
	t.Helper()
	Query(t, a, `SELECT count(*), COALESCE(group_concat(status || ':' || COALESCE(outcome, ''), ' '), '') FROM runs WHERE req_id = 'R-m1' AND role = 'coder'`, &n, &statuses)
	return
}

// failTransition makes every write that moves the requirement into machine
// state `to` abort, as a daemon dying before that commit would leave the
// database: the transaction (run end, cost, new state) is rolled back whole.
func FailTransition(t *testing.T, a *app.App, to string) {
	SqlExec(t, a, `CREATE TRIGGER crash_window BEFORE UPDATE ON requirements WHEN json_extract(NEW.bp, '$.state') = '`+to+`' AND COALESCE(json_extract(OLD.bp, '$.state'), '') <> '`+to+`' BEGIN SELECT RAISE(ABORT, 'daemon died here'); END`)
}

// worldWith is blueprintWorld with the coder's scripts picked per launch and
// the session turn limit set.
func WorldWith(t *testing.T, q *ScriptQueue, maxTurns int) (*Fixture, *app.App, *clock.Fake, app.Config) {
	return WorldModels(t, q, maxTurns, nil)
}

// worldModels is worldWith with some role models overridden.
func WorldModels(t *testing.T, q *ScriptQueue, maxTurns int, models map[string]string) (*Fixture, *app.App, *clock.Fake, app.Config) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	cfg.ScriptFor, cfg.SessionMaxTurns = q.Pick, maxTurns
	cfg.Models = maps.Clone(cfg.Models)
	if cfg.Models == nil {
		cfg.Models = map[string]string{}
	}
	maps.Copy(cfg.Models, models)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk, cfg
}

// outOfTurns is a coder that uses its turns without writing a result.
func OutOfTurns(turns int, before ...scripted.Action) scripted.Script {
	return scripted.Script{Actions: append(before, scripted.Action{Say: "still working"},
		scripted.Action{Finish: &scripted.Finish{Turns: turns, Input: 10, Output: 2, Text: "out of turns"}})}
}

// resumed marks a script that only runs as a resumed session.
func Resumed(s scripted.Script) scripted.Script { s.NeedResume = true; return s }

func BpField(t *testing.T, a *app.App, path string) (v string) {
	t.Helper()
	Query(t, a, `SELECT COALESCE(CAST(json_extract(bp, '`+path+`') AS TEXT), '') FROM requirements WHERE id = 'R-m1'`, &v)
	return v
}

// crashed is a coder that spent its turns and cost, then died with a non-zero
// exit and no result.json (what claude -p does on error_max_turns, D-251).
func Crashed(turns int, cost float64) scripted.Script {
	one := 1
	return scripted.Script{Actions: []scripted.Action{{Say: "still working"},
		{Finish: &scripted.Finish{Turns: turns, CostUSD: cost, Input: 10, Output: 2, Text: "out of turns", IsError: true}},
		{Exit: &one}}}
}

func BlueprintWorld(t *testing.T) (*Fixture, *app.App, *clock.Fake) {
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	a, err := app.Compose(context.Background(), f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return f, a, clk
}

// driveBlueprint ticks until R-m1's machine is in want.
func DriveBlueprint(t *testing.T, a *app.App, clk *clock.Fake, max int, want string, afterTick ...func()) {
	t.Helper()
	DriveBlueprintReq(t, a, clk, ReqID, max, want, afterTick...)
}

// DriveBlueprintReq is DriveBlueprint for the requirement id.
func DriveBlueprintReq(t *testing.T, a *app.App, clk *clock.Fake, id string, max int, want string, afterTick ...func()) {
	t.Helper()
	var st string
	for tick := 1; tick <= max && st != want; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		for _, f := range afterTick {
			f()
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = '`+id+`'`, &st)
	}
	if st != want {
		var bp string
		Query(t, a, `SELECT bp FROM requirements WHERE id = '`+id+`'`, &bp)
		t.Fatalf("blueprint state %q after %d ticks, want %s; bp=%s", st, max, want, bp)
	}
}

// collectContexts is an afterTick hook that copies every run's context.md into
// out before the run directory is removed (D-086).
func CollectContexts(f *Fixture, out map[string]string) func() {
	return func() {
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "context.md"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				out[filepath.Base(filepath.Dir(m))] = string(b)
			}
		}
	}
}

func InsertBlueprintReq(t *testing.T, a *app.App) {
	ctx := context.Background()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(ctx, a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

func SqlExec(t *testing.T, a *app.App, q string, args ...any) {
	t.Helper()
	err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// insertLegacyRow stores a historic legacy-flow requirement the way an old
// database holds one: a raw row, since creating one is refused (D-260).
func InsertLegacyRow(t *testing.T, a *app.App, id string, size model.Size) {
	t.Helper()
	r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: size,
		Spec: model.Spec{Title: "old", Goal: "old", Change: []string{"a.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When x the system shall y", Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, r); err != nil {
		t.Fatal(err)
	}
}

// ReleaseFIFO lets the session held at a scripted Block action on path go on:
// it writes the one byte the session waits for. The open waits for the
// session to have the FIFO open; the byte, not the close, is the signal (see
// scripted.Action.Block).
func ReleaseFIFO(t testing.TB, path string) {
	t.Helper()
	w, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
}
