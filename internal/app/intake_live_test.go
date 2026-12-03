package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const liveIntakeBudget = 10 * time.Minute

// TestIntakeLive runs D-098 for real: the real Telegram chat, the real claude
// CLI in a real srt sandbox, a read-only-in-effect copy of the test
// repository's default branch. It sends the owner a prompt, then serves intake
// turns for up to ten minutes until the owner taps [提交], and asserts that the
// requirement is submitted with a spec the validator accepts. No pull request
// is opened and nothing is merged: the submitted requirement is left in the
// temporary database, which is deleted with the test. Each Run's model, cost
// and turns are logged.
//
// Gated by FOREMAN_TEST_TELEGRAM_TOKEN_FILE, FOREMAN_TEST_TELEGRAM_CHAT,
// FOREMAN_TEST_CLAUDE_TOKEN_FILE, FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and
// FOREMAN_TEST_GITHUB_REPO (owner/name; the default branch is cloned over
// HTTPS, so a public repository or the one the environment can already
// reach). FOREMAN_TEST_GITHUB_TOKEN_FILE is optional and, when set, is used
// for the clone and the rate-limit probe (uncertain whether an anonymous
// session is enough for a private repository: it is not).
func TestIntakeLive(t *testing.T) {
	get := os.Getenv
	tgFile, chatStr, clFile := get("FOREMAN_TEST_TELEGRAM_TOKEN_FILE"), get("FOREMAN_TEST_TELEGRAM_CHAT"), get("FOREMAN_TEST_CLAUDE_TOKEN_FILE")
	srt, node, repo := get("FOREMAN_TEST_SRT"), get("FOREMAN_TEST_NODE_DIR"), get("FOREMAN_TEST_GITHUB_REPO")
	if tgFile == "" || chatStr == "" || clFile == "" || srt == "" || node == "" || repo == "" {
		t.Skip("FOREMAN_TEST_TELEGRAM_TOKEN_FILE, FOREMAN_TEST_TELEGRAM_CHAT, FOREMAN_TEST_CLAUDE_TOKEN_FILE, FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and FOREMAN_TEST_GITHUB_REPO must all be set")
	}
	chat, err := strconv.ParseInt(chatStr, 10, 64)
	if err != nil {
		t.Fatal("FOREMAN_TEST_TELEGRAM_CHAT is not a number")
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" {
		t.Fatalf("FOREMAN_TEST_GITHUB_REPO %q is not owner/name", repo)
	}
	// Token files are read here; values are only passed on, never logged.
	tgTok, claudeTok, ghTok := readTokenFile(t, tgFile), readTokenFile(t, clFile), ""
	if f := get("FOREMAN_TEST_GITHUB_TOKEN_FILE"); f != "" {
		ghTok = readTokenFile(t, f)
	}
	redact := func(s string) string {
		for _, v := range []string{tgTok, claudeTok, ghTok} {
			if v != "" {
				s = strings.ReplaceAll(s, v, "[secret]")
			}
		}
		return s
	}

	home := shortHome(t)
	secrets := filepath.Join(home, "secrets")
	if err := os.MkdirAll(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secrets, "foreman."+telegramTokenName), []byte(tgTok), 0o600); err != nil {
		t.Fatal(err)
	}
	ownerHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Home: home, Project: "p", Remote: "https://github.com/" + repo + ".git", Repo: ops.Repo{Owner: owner, Name: name},
		GitHubToken: ghTok, ModelToken: claudeTok, Clock: clock.Real(), SrtPath: srt, NodeDir: node, OwnerHome: ownerHome,
		Toolchain:  launch.Mise{EmptyConfig: filepath.Join(home, "githome", "mise", "config.toml")},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Harness:    "claude", Models: map[string]string{"intake": "sonnet"}, SessionTimeout: 5 * time.Minute, SessionMaxTurns: 20,
		Path: wsgit.SystemPath(), Ledger: ledger.New(), SecretsDir: secrets, Notify: schema.Notify{ChatID: chat},
		Constitution: "C-01: only the program changes state. C-08: no credentials in the repository or in logs.",
		Logf:         func(format string, args ...any) { t.Log(redact(strings.TrimSpace(fmt.Sprintf(format, args...)))) },
	}
	budget, cancel := context.WithTimeout(context.Background(), liveIntakeBudget) // hang-guard
	defer cancel()
	a, err := Compose(budget, cfg)
	if err != nil {
		t.Fatalf("compose: %s", redact(err.Error()))
	}
	defer a.Close()
	run, _, err := a.SetupNotify(cfg)
	if err != nil || run == nil {
		t.Fatalf("notify is off: %v", err)
	}
	wait := run.Start(budget)
	defer func() { cancel(); wait() }() // cancel first: the notify goroutines run until budget ends

	t.Log("Telegram: send /new, describe a small requirement (for example: add a function that doubles a number, with a test), answer the questions, then tap [提交]. You have 10 minutes.")
	submitted := func() (id string) {
		_ = a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT id FROM requirements WHERE status = 'submitted' LIMIT 1`).Scan(&id)
		})
		return id
	}
	var reqID string
	serveCtx, stop := context.WithCancel(budget)
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- a.Serve(serveCtx, cfg, LoopOptions{Tick: 3 * time.Second, Out: io.Discard, OnTick: func(bool, error) {
			if reqID = submitted(); reqID != "" {
				stop()
			}
		}})
	}()
	<-done
	a.Sched.WaitSessions()
	if reqID == "" {
		t.Fatalf("no requirement was submitted within %v (budget error: %v)", liveIntakeBudget, budget.Err())
	}

	var specJSON, size string
	if err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT spec, size FROM requirements WHERE id = ?`, reqID).Scan(&specJSON, &size)
	}); err != nil {
		t.Fatal(err)
	}
	var spec model.Spec
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		t.Fatalf("stored spec: %v", err)
	}
	d := model.Draft{SchemaVersion: validate.DraftSchemaVersion, ReqID: reqID, Size: model.Size(size), Ready: true, Spec: spec}
	if size == string(model.SizeS) {
		var goal, acc, touches sql.NullString
		_ = a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT goal, '', '' FROM steps WHERE req_id = ? LIMIT 1`, reqID).Scan(&goal, &acc, &touches)
		})
		if !goal.Valid || goal.String == "" {
			t.Errorf("size s requirement %s has no single step", reqID)
		}
		d.SingleStep = &model.SingleStep{Goal: goal.String, Acceptance: ids(spec), Touches: []string{"x"}}
	}
	if problems, _, _ := validate.Draft(d); len(problems) != 0 {
		t.Errorf("the submitted spec of %s fails validation: %v", reqID, problems)
	}
	logIntakeCosts(t, a)
}

func ids(s model.Spec) (out []string) {
	for _, o := range s.Outcome {
		out = append(out, o.ID)
	}
	return out
}

// logIntakeCosts logs model, outcome, turns and cost of every intake Run.
func logIntakeCosts(t *testing.T, a *App) {
	t.Helper()
	var total float64
	var runs int
	err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT id, COALESCE(model, ''), COALESCE(outcome, ''), COALESCE(usage, '{}') FROM runs WHERE role = 'intake' ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, m, outcome, usage string
			if err := rows.Scan(&id, &m, &outcome, &usage); err != nil {
				return err
			}
			var u struct {
				Turns   int     `json:"turns"`
				CostUSD float64 `json:"cost_usd"`
			}
			_ = json.Unmarshal([]byte(usage), &u)
			runs++
			total += u.CostUSD
			t.Logf("intake run %s model %s outcome %s: %d turns, %.4f USD", id, m, outcome, u.Turns, u.CostUSD)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if runs > 0 {
		t.Logf("total: %.4f USD over %d intake runs, %.4f USD per turn", total, runs, total/float64(runs))
	}
}

// readTokenFile reads a token file; the value is never printed.
func readTokenFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		t.Fatal("token file is empty")
	}
	return tok
}
