package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	plstate "github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// answerRig serves the answer and asks commands of a real App over a real
// socket, on a scheduler that owns the requirements it answers for.
func answerRig(t *testing.T) (*healthRig, string) {
	t.Helper()
	r := newHealthRig(t)
	home := shortDir(t)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, server.Source{Answer: r.app.Answer, Asks: r.app.Asks, Cancel: r.app.Cancel, Keeper: r.app.keeperHooks(nil, home, r.clk)}.Handler())
	}()
	t.Cleanup(func() { cancel(); <-done })
	return r, server.SocketPath(home)
}

func askRow(t *testing.T, a *App, id string) (status, answer string) {
	t.Helper()
	err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT status, COALESCE(answer, '') FROM asks WHERE id = ?`, id).Scan(&status, &answer)
	})
	if err != nil {
		t.Fatal(err)
	}
	return status, answer
}

func costCap(t *testing.T, a *App, req string) (c float64) {
	t.Helper()
	err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT json_extract(bp, '$.cost_cap') FROM requirements WHERE id = ?`, req).Scan(&c)
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// test:answer-command-raise-reaches-state (D-281): `foreman answer <Q> raise`
// of an H4 hold_cost ask takes the same path as the Telegram tap: the
// requirement leaves hold_cost with the raised cap stored and the ask closed.
func TestAnswerCommandRaiseReachesState(t *testing.T) {
	ctx := context.Background()
	r, sock := answerRig(t)
	askID, _ := bpAsk(t, r.app, r.clk, "R-a-1")
	before := costCap(t, r.app, "R-a-1")
	if got := bpState(t, r.app, "R-a-1"); got != "hold_cost" {
		t.Fatalf("state %q before, want hold_cost", got)
	}
	msg, err := client.Answer(ctx, sock, askID, "raise", "", "")
	if err != nil || !strings.Contains(msg, "已回答") {
		t.Fatalf("answer: %q, %v", msg, err)
	}
	if got := bpState(t, r.app, "R-a-1"); got == "hold_cost" {
		t.Errorf("state is still hold_cost after raise")
	}
	if after := costCap(t, r.app, "R-a-1"); after <= before {
		t.Errorf("cost cap %v -> %v: not raised", before, after)
	}
	if st, ans := askRow(t, r.app, askID); st != "answered" || ans != "raise" {
		t.Errorf("ask %s/%s, want answered/raise", st, ans)
	}
}

// test:answer-command-refuses-bad-input (D-281): an option the ask does not
// offer, an unknown Q-id and a second answer are refused and change nothing.
func TestAnswerCommandRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	r, sock := answerRig(t)
	askID, _ := bpAsk(t, r.app, r.clk, "R-a-2")
	before := costCap(t, r.app, "R-a-2")
	if _, err := client.Answer(ctx, sock, askID, "bogus", "", ""); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("invalid option: %v", err)
	}
	if got := bpState(t, r.app, "R-a-2"); got != "hold_cost" || costCap(t, r.app, "R-a-2") != before {
		t.Errorf("invalid option changed state to %q", got)
	}
	if st, _ := askRow(t, r.app, askID); st != "open" {
		t.Errorf("invalid option closed the ask: %s", st)
	}
	if _, err := client.Answer(ctx, sock, "Q-none-1", "raise", "", ""); err == nil || !strings.Contains(err.Error(), "Q-none-1") {
		t.Errorf("unknown ask: %v", err)
	}
	if _, err := client.Answer(ctx, sock, askID, "drop", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Answer(ctx, sock, askID, "raise", "", ""); err == nil || !strings.Contains(err.Error(), "已处理") {
		t.Errorf("second answer: %v", err)
	}
	if got := bpState(t, r.app, "R-a-2"); got != "dropped" {
		t.Errorf("second answer moved the requirement: %q", got)
	}
	if st, ans := askRow(t, r.app, askID); st != "answered" || ans != "drop" {
		t.Errorf("ask %s/%s, want answered/drop", st, ans)
	}
}

// test:asks-command-lists-open-asks (D-281): `foreman asks` prints Q-id, R-id,
// H-code, the first line of the question and the option ids of each open ask,
// and leaves answered ones out.
func TestAsksCommandListsOpenAsks(t *testing.T) {
	ctx := context.Background()
	r, sock := answerRig(t)
	if out, err := client.Asks(ctx, sock); err != nil || !strings.Contains(out, "没有") {
		t.Fatalf("no asks: %q, %v", out, err)
	}
	q1, _ := bpAsk(t, r.app, r.clk, "R-a-3")
	q2, _ := bpAsk(t, r.app, r.clk, "R-a-4")
	if _, err := client.Answer(ctx, sock, q2, "drop", "", ""); err != nil {
		t.Fatal(err)
	}
	out, err := client.Asks(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{q1, "R-a-3", "H4", "raise", "drop"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, q2) || strings.Contains(out, "R-a-4") {
		t.Errorf("listing shows an answered ask:\n%s", out)
	}
	if n := strings.Count(strings.TrimSpace(out), "\n"); n != 0 {
		t.Errorf("one open ask must be one line, got %d extra lines:\n%s", n, out)
	}
}

// test:cancel-closes-open-hold-ask (D-281): cancelling a requirement that waits
// on a hold ask closes that ask, so it is not asked again.
func TestCancelClosesOpenHoldAsk(t *testing.T) {
	ctx := context.Background()
	r, _ := answerRig(t)
	askID, _ := bpAsk(t, r.app, r.clk, "R-a-5")
	if _, err := r.app.Cancel(ctx, "R-a-5"); err != nil {
		t.Fatal(err)
	}
	if st, ans := askRow(t, r.app, askID); st != "answered" || ans != "drop" {
		t.Errorf("ask %s/%s after cancel, want answered/drop", st, ans)
	}
	if got := bpState(t, r.app, "R-a-5"); got != "dropped" {
		t.Errorf("state %q after cancel", got)
	}
}

// TestKeeperLiveReachesRequirements: a good deploy the keeper reports over the
// socket marks the merged requirement live in work.db and answers its title
// for the keeper's one notice (D-331).
func TestKeeperLiveReachesRequirements(t *testing.T) {
	r, sock := answerRig(t)
	home := t.TempDir() // the keeper's home: the service runs "d", which the report names
	if err := os.MkdirAll(filepath.Join(home, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "services.toml"), []byte("[services.demo]\nway = \"docker\"\nrepo = \"acme/demo\"\ndeploy = \"auto\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "services", "demo", "releases", "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "d"), filepath.Join(home, "services", "demo", "current")); err != nil {
		t.Fatal(err)
	}
	r.app.live = &liveRun{Tracker: &livetrack.Tracker{DB: r.stores.Work, Clock: r.clk}, Repos: map[string]string{"acme/demo": "demo"}, home: home, repoOf: map[string]string{"demo": "acme/demo"}}
	seed := model.Requirement{ID: "R-demo-1", Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint, SpecVersion: 1,
		Branch: "foreman/x", Status: model.StatusSubmitted, Size: model.SizeS, Spec: model.Spec{Title: "add the export button"}}
	if e := plstate.InsertRequirement(context.Background(), r.stores.Work, seed); e != nil { // C-01: the sanctioned writer
		t.Fatal(e)
	}
	err := r.stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES ('R-demo-1', 'demo', '2026-01-01T00:00:00.000000000Z', 'sha-1', '["src/a.go"]')`)
		return err
	})
	titles, kerr := client.KeeperLive(context.Background(), sock, "acme/demo", "d", []string{"d", "sha-1"})
	var state string
	_ = r.stores.Work.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(`SELECT state FROM req_live`).Scan(&state) })
	if err != nil || kerr != nil || strings.Join(titles, "|") != "add the export button" || state != "live" {
		t.Fatalf("titles %q state %q errs %v %v", titles, state, err, kerr)
	}
}
