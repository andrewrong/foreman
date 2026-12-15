package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// These tests run the whole intake path of D-098 on the composed daemon: a
// fake Telegram server (the library's server URL points at it), the real
// scheduler, state machine and database, and the scripted model standing in
// for claude. Nothing sleeps: the daemon is stepped by Tick on a fake clock and
// every wait on the fake server is bounded by testWait.

const owner = "R-p-1" // the id the first /new of a fresh daemon gets

// say queues a text message update from chat.
func (f *fakeAPI) say(updateID, chat int64, text string) {
	u, _ := json.Marshal(map[string]any{"update_id": updateID, "message": map[string]any{
		"message_id": updateID, "date": 1, "from": map[string]any{"id": chat, "is_bot": false, "first_name": "o"},
		"chat": map[string]any{"id": chat, "type": "private"}, "text": text}})
	f.mu.Lock()
	f.updates, f.ids = append(f.updates, u), append(f.ids, updateID)
	f.mu.Unlock()
	f.wake <- struct{}{}
}

// texts are the messages the daemon sent to the owner, in order.
func (f *fakeAPI) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.sent {
		s, _ := m["text"].(string)
		out = append(out, s)
	}
	return out
}

// buttons are the callback data of the keyboard of sent message i.
func (f *fakeAPI) buttons(i int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	mk, _ := f.sent[i]["reply_markup"].(map[string]any)
	var out []string
	rows, _ := mk["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			out = append(out, fmt.Sprintf("%s=%s", b.(map[string]any)["text"], b.(map[string]any)["callback_data"]))
		}
	}
	return out
}

// scriptQueue hands the n-th intake Run the n-th pushed script (the last one repeats).
type scriptQueue struct {
	t     *testing.T
	dir   string
	paths []string
	next  int
}

func (q *scriptQueue) push(draft *model.Draft, reply string) {
	q.t.Helper()
	acts := []scripted.Action{}
	if draft != nil {
		raw, _ := json.Marshal(draft)
		acts = append(acts, scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/draft.json", Content: string(raw)}})
	}
	acts = append(acts, scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/reply.md", Content: reply}},
		scripted.Action{Finish: &scripted.Finish{Turns: 2, CostUSD: 0.01, Input: 100, Output: 20, Text: "done"}})
	raw, _ := json.Marshal(scripted.Script{Actions: acts})
	p := filepath.Join(q.dir, fmt.Sprintf("i%d.json", len(q.paths)))
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		q.t.Fatal(err)
	}
	q.paths = append(q.paths, p)
}

func (q *scriptQueue) pick(role api.Role, _ string) string {
	if role != api.RoleIntake || len(q.paths) == 0 {
		return ""
	}
	i := min(q.next, len(q.paths)-1)
	q.next++
	return q.paths[i]
}

type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, format+"\n", args...)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type intakeRig struct {
	t    *testing.T
	api  *fakeAPI
	app  *App
	clk  *clock.Fake
	q    *scriptQueue
	logs *logBuf
	home string
	next int64 // the next update id
}

// githubStub answers the one call Compose and every Tick make: the rate limit.
func githubStub(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/contents/.github/workflows"): // OB-7
			_, _ = io.WriteString(w, `[{"name":"secrets.yml","type":"file","path":".github/workflows/secrets.yml"}]`)
			return
		case strings.HasSuffix(r.URL.Path, "/secrets.yml"):
			_, _ = io.WriteString(w, `{"name":"secrets.yml","type":"file","encoding":"base64","content":"`+base64.StdEncoding.EncodeToString([]byte("on:\n  push:\njobs:\n  s:\n    steps:\n      - uses: gitleaks/gitleaks-action@v2\n"))+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"resources":{"core":{"limit":5000,"remaining":5000,"reset":1800003600},"graphql":{"limit":5000,"remaining":5000,"reset":1800003600}}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// editText is the text of edit i of the fake server.
func (f *fakeAPI) editText(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, _ := f.edits[i]["text"].(string)
	return s
}

// seedRemoteFiles makes a bare repository with one commit on main holding files.
func seedRemoteFiles(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	ctx := context.Background()
	g, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "seedhome"), Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	for name, body := range files {
		testkit.WriteFile(t, filepath.Join(work, name), body)
	}
	for _, c := range []struct {
		dir  string
		args []string
	}{{"", []string{"init", "--bare", "-b", "main", remote}}, {work, []string{"init", "-b", "main"}}, {work, []string{"add", "-A"}},
		{work, []string{"commit", "-m", "seed"}}, {work, []string{"push", remote, "HEAD:refs/heads/main"}}} {
		if _, err := g.Run(ctx, c.dir, c.args...); err != nil {
			t.Fatal(err)
		}
	}
	return remote
}

// seedRemote is seedRemoteFiles with a README only.
func seedRemote(t *testing.T, root string) string {
	t.Helper()
	return seedRemoteFiles(t, root, map[string]string{"README.md": "demo\n"})
}

func newIntakeRig(t *testing.T) *intakeRig {
	t.Helper()
	home := shortHome(t)
	secrets := filepath.Join(home, "secrets")
	testkit.WriteFile(t, filepath.Join(secrets, "foreman."+telegramTokenName), testToken)
	r := &intakeRig{t: t, api: newFakeAPI(t), clk: clock.NewFake(time.Unix(1_800_000_000, 0)), logs: &logBuf{}, home: home, next: 1,
		q: &scriptQueue{t: t, dir: t.TempDir()}}
	cfg := Config{Home: home, Project: "p", Remote: seedRemote(t, shortHome(t)), Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		GitHubBase: githubStub(t), GitHubToken: "test-token", Clock: r.clk, Harness: "scripted", Models: map[string]string{"intake": "sonnet"},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		ScriptFor:  r.q.pick, Path: wsgit.SystemPath(), Ledger: ledger.New(), SecretsDir: secrets, Logf: r.logs.logf,
		Notify: schema.Notify{ChatID: ownerChat}, TelegramURL: r.api.srv.URL, TelegramMinInterval: -1}
	app, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.app = app
	run, _, err := app.SetupNotify(cfg)
	if err != nil || run == nil {
		t.Fatalf("notify is off: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	wait := run.Start(ctx)
	t.Cleanup(func() {
		cancel()
		wait()
		app.Sched.WaitSessions()
		app.Close()
	})
	return r
}

func (r *intakeRig) write(text string) {
	r.api.say(r.next, ownerChat, text)
	r.next++
}

func (r *intakeRig) count(query string, args ...any) (n int) {
	r.t.Helper()
	err := r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(query, args...).Scan(&n) })
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

// waitDB spins (no sleeping) until query counts want rows, within testWait.
func (r *intakeRig) waitDB(what, query string, want int) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testWait) // hang-guard
	defer cancel()
	for r.count(query) != want {
		select {
		case <-ctx.Done():
			r.t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}

func (r *intakeRig) ownerTurns(n int) {
	r.t.Helper()
	r.waitDB(fmt.Sprintf("%d owner turns", n), `SELECT COUNT(*) FROM intake_turns WHERE speaker = 'owner'`, n)
}

func (r *intakeRig) tick() {
	r.t.Helper()
	r.clk.Advance(time.Second)
	if _, err := r.app.Sched.Tick(context.Background()); err != nil {
		r.t.Fatalf("tick: %v", err)
	}
	r.app.Sched.WaitSessions() // a real process exit, not a sleep
}

// until ticks until cond holds, failing after max ticks.
func (r *intakeRig) until(what string, cond func() bool) {
	r.t.Helper()
	for i := 0; i < 30; i++ {
		if cond() {
			return
		}
		r.tick()
	}
	r.t.Fatalf("%s: not reached after 30 ticks; sent %q", what, r.api.texts())
}

// replied ticks until the daemon has sent n messages in all.
func (r *intakeRig) replied(n int) {
	r.t.Helper()
	r.until(fmt.Sprintf("message %d", n), func() bool { return r.api.count(func(f *fakeAPI) int { return len(f.sent) }) >= n })
}

// contextOf is the context.md of the intake Run in flight (read before the
// next Tick collects it and removes the run directory).
func (r *intakeRig) contextOf() string {
	r.t.Helper()
	files, _ := filepath.Glob(filepath.Join(r.home, "runs", "*", "context.md"))
	if len(files) != 1 {
		r.t.Fatalf("want one run directory in flight, found %v", files)
	}
	raw := testkit.ReadFile(r.t, files[0])
	return raw
}

func (r *intakeRig) stored() (title string, size, status string) {
	r.t.Helper()
	var spec string
	err := r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT spec, size, status FROM requirements WHERE id = ?`, owner).Scan(&spec, &size, &status)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	var sp model.Spec
	if err := json.Unmarshal([]byte(spec), &sp); err != nil {
		r.t.Fatal(err)
	}
	return sp.Title, size, status
}

func spec(title string) model.Spec {
	return model.Spec{Title: title, Goal: "the owner wants to slow polling when quota is tight",
		Current: []model.Ref{{Module: "root", Path: "README.md"}},
		Change:  []string{"read the interval from a setting"},
		Outcome: []model.Acceptance{{ID: "A1", EARS: "当 配置的轮询间隔改变时，系统应当在下一轮轮询使用新值",
			Verify: model.VerifyTest, VerifyDetail: "the next poll waits the new interval", SandboxOK: true}}}
}

func partial(size model.Size) *model.Draft {
	return &model.Draft{SchemaVersion: 1, ReqID: owner, Size: size, Spec: model.Spec{Title: "poll interval"},
		OpenQuestions: []string{"which module reads it?"}}
}

func ready(size model.Size) *model.Draft {
	d := &model.Draft{SchemaVersion: 1, ReqID: owner, Size: size, Ready: true, Kind: "behavior", Layers: []string{"compute"}, EstLines: 100, Spec: spec("poll interval")}
	if size == model.SizeS {
		d.SingleStep = &model.SingleStep{Goal: "read the interval", Acceptance: []string{"A1"}, Touches: []string{"root"}}
	}
	return d
}

func runsOf(r *intakeRig) (models []string) {
	err := r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT COALESCE(model, '') || '/' || COALESCE(outcome, '') || '/' || COALESCE(json_extract(usage, '$.turns'), 0) FROM runs WHERE role = 'intake' ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			models = append(models, s)
		}
		return rows.Err()
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return models
}

func (r *intakeRig) nextID() int64 { r.next++; return r.next - 1 }

func (r *intakeRig) waitSent(n int) {
	r.t.Helper()
	await(r.t, r.api, fmt.Sprintf("%d messages", n), func(f *fakeAPI) bool { return len(f.sent) >= n })
}

func (r *intakeRig) waitEdits(n int) {
	r.t.Helper()
	await(r.t, r.api, fmt.Sprintf("%d edits", n), func(f *fakeAPI) bool { return len(f.edits) >= n })
}
