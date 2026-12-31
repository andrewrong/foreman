package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const scanWorkflow = "on:\n  pull_request:\njobs:\n  s:\n    steps:\n      - uses: gitleaks/gitleaks-action@v2\n"

// workflowHub is a fake GitHub whose .github/workflows holds the given files.
type workflowHub struct {
	mu    sync.Mutex
	files map[string]string
	refs  []string // the ref query of every workflows read
	srv   *httptest.Server

	protStatus int // when set, the answer to the branch protection read
	protBody   string
	repoStatus int // when set, the answer to the repository read
	repoBody   string
}

func newWorkflowHub(t *testing.T) *workflowHub {
	t.Helper()
	h := &workflowHub{files: map[string]string{}}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		const dir = "/contents/.github/workflows"
		_, rest, isContents := strings.Cut(r.URL.Path, dir)
		if isContents {
			h.refs = append(h.refs, r.URL.Query().Get("ref"))
		}
		switch {
		case h.protStatus != 0 && strings.HasSuffix(r.URL.Path, "/protection"):
			w.WriteHeader(h.protStatus)
			_, _ = io.WriteString(w, h.protBody)
		case h.repoStatus != 0 && r.URL.Path == "/repos/acme/widgets":
			w.WriteHeader(h.repoStatus)
			_, _ = io.WriteString(w, h.repoBody)
		case isContents && rest == "" && len(h.files) > 0:
			var list []string
			for name := range h.files {
				list = append(list, `{"name":"`+name+`","type":"file","path":".github/workflows/`+name+`"}`)
			}
			_, _ = io.WriteString(w, "["+strings.Join(list, ",")+"]")
		case isContents && strings.HasPrefix(rest, "/") && h.files[rest[1:]] != "":
			_, _ = io.WriteString(w, `{"name":"`+rest[1:]+`","type":"file","encoding":"base64","content":"`+base64.StdEncoding.EncodeToString([]byte(h.files[rest[1:]]))+`"}`)
		case isContents:
			http.NotFound(w, r)
		default:
			_, _ = io.WriteString(w, `{"resources":{"core":{"limit":5000,"remaining":5000,"reset":1800003600},"graphql":{"limit":5000,"remaining":5000,"reset":1800003600}}}`)
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *workflowHub) set(name, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if text == "" {
		delete(h.files, name)
		return
	}
	h.files[name] = text
}

// scriptedConfig is the daemon config the scripted-harness tests start from:
// project p of acme/widgets over remote, with GitHub at ghBase.
func scriptedConfig(home, remote, ghBase string) Config {
	return Config{Home: home, Project: "p", Remote: remote, Repo: ops.Repo{Owner: "acme", Name: "widgets"},
		GitHubBase: ghBase, GitHubToken: "test-token", Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), Harness: "scripted",
		Models:     map[string]string{},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Path:       wsgit.SystemPath(), Ledger: ledger.New()}
}

// composeApp composes cfg and closes the app with the test.
func composeApp(t *testing.T, cfg Config) *App {
	t.Helper()
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if a.Watch != nil {
		a.Watch.Tmp = &lowTmp{free: 90} // plenty of space, never the host's real tmp root (its free space must not leak into notices)
	}
	return a
}

func composeP(t *testing.T, hub *workflowHub, home string) *App {
	t.Helper()
	return composeApp(t, scriptedConfig(home, seedRemote(t, shortHome(t)), hub.srv.URL))
}

func failedIDs(a *App) []string {
	var ids []string
	for _, r := range a.Onboard.Failures("p") {
		ids = append(ids, r.ID)
	}
	return ids
}

func onboardAgain(t *testing.T, a *App) {
	t.Helper()
	if _, err := a.OnboardCommand(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
}

// test:project-not-served-without-privacy-config (D-127, D-133): a project is
// served only while OB-4..OB-8 pass. Terms files are created from a comment-only
// template and never overwritten; a missing secret-scan workflow (OB-7) and a
// hit of the terms lists in the default branch (OB-8, global or project list)
// each stop the project; everything else in the baseline is only reported.
func TestProjectNotServedWithoutPrivacyConfig(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	home := shortHome(t)
	a := composeP(t, hub, home)
	global, project := TermsPath(home), ProjectTermsPath(home, "p")

	// No workflow: OB-7 fails and the project is not served; the lists were
	// created (0600), are comment-only: the global one is unconfirmed, the project one (OB-5) passes (D-146).
	// The gate cannot use a global list without a word, so OB-6 holds too (D-708).
	if a.Onboard.Served("p") || !slices.Equal(failedIDs(a), []string{"OB-7", "OB-6"}) {
		t.Fatalf("served = %v, failed = %v; want unserved with OB-7 and OB-6 failing", a.Onboard.Served("p"), failedIDs(a))
	}
	for _, path := range []string{global, project} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("terms file %s: %v, %v; want it created with mode 0600", filepath.Base(path), fi, err)
		}
	}
	if len(a.OnboardLines()) == 0 {
		t.Error("status shows nothing for an unserved project")
	}

	// The owner adds the workflow: still held for the word-less global list.
	hub.set("secrets.yml", scanWorkflow)
	onboardAgain(t, a)
	if a.Onboard.Served("p") || !slices.Equal(failedIDs(a), []string{"OB-6"}) {
		t.Fatalf("comment-only global list: served = %v, failed = %v", a.Onboard.Served("p"), failedIDs(a))
	}
	var unconfirmed []string
	err := a.Stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT ob_id FROM onboarding_checks WHERE project = 'p' AND status = 'unconfirmed' ORDER BY ob_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			unconfirmed = append(unconfirmed, id)
		}
		return rows.Err()
	})
	if err != nil || !slices.Equal(unconfirmed, []string{"OB-4"}) {
		t.Fatalf("recorded unconfirmed = %v, %v; want OB-4 only", unconfirmed, err)
	}
	testkit.WriteFile(t, global, "fixtureownerword\n")
	if !a.Onboard.Served("p") {
		t.Fatalf("with a word in the global list the project is unserved: %v", failedIDs(a))
	}

	var files int
	if err := a.Stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT files FROM onboarding_baseline WHERE project = 'p'`).Scan(&files)
	}); err != nil || files == 0 {
		t.Fatalf("baseline record: %d files, %v", files, err)
	}

	// A hand-written comment-only project list is left as it is.
	testkit.WriteFile(t, project, "# owner's note\n")
	onboardAgain(t, a)
	if raw, _ := os.ReadFile(project); string(raw) != "# owner's note\n" {
		t.Fatalf("an existing project list was rewritten: %q", raw)
	}

	// A global term found in the default branch (README holds "demo") blocks,
	// whatever the project list holds; deleting the term releases the project.
	testkit.WriteFile(t, global, "demo\n")
	onboardAgain(t, a)
	if a.Onboard.Served("p") || !slices.Equal(failedIDs(a), []string{"OB-8"}) {
		t.Fatalf("global term hit: served = %v, failed = %v; want OB-8 failing", a.Onboard.Served("p"), failedIDs(a))
	}
	testkit.WriteFile(t, global, "fixtureownerword\n")
	onboardAgain(t, a)
	if !a.Onboard.Served("p") {
		t.Fatalf("after the owner removed the term the project is unserved: %v", failedIDs(a))
	}

	// The project list adds to the global one.
	testkit.WriteFile(t, project, "demo\n")
	onboardAgain(t, a)
	if a.Onboard.Served("p") || !slices.Equal(failedIDs(a), []string{"OB-8"}) {
		t.Fatalf("project term hit: served = %v, failed = %v", a.Onboard.Served("p"), failedIDs(a))
	}

	// A workflow without a secret scan does not count; the report is by OB id.
	testkit.WriteFile(t, project, "# none\n")
	hub.set("secrets.yml", "on:\n  push:\njobs:\n  t:\n    steps:\n      - run: go test ./...\n")
	onboardAgain(t, a)
	if a.Onboard.Served("p") || !slices.Equal(failedIDs(a), []string{"OB-7"}) {
		t.Fatalf("workflow without a scan: served = %v, failed = %v", a.Onboard.Served("p"), failedIDs(a))
	}
}

// An unreadable terms list fails closed: OB-4 or OB-5 fails and the project is
// not served, rather than being scanned with no terms.
func TestUnreadableTermsListStopsProject(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	home := shortHome(t)
	testkit.WriteFile(t, TermsPath(home), "fixtureownerword\n")
	a := composeP(t, hub, home)
	if !a.Onboard.Served("p") {
		t.Fatalf("baseline setup: unserved: %v", failedIDs(a))
	}
	if l := strings.Join(a.StartupLines(), "\n"); !strings.Contains(l, "git-version-sandbox: ok") { // D-701
		t.Errorf("startup checks: %s", l)
	}
	if err := os.Chmod(ProjectTermsPath(home, "p"), 0); err != nil {
		t.Fatal(err)
	}
	onboardAgain(t, a)
	if a.Onboard.Served("p") {
		t.Fatal("an unreadable project list must stop the project")
	}
}

// test:onboard-unusable-list-holds-and-resumes (D-714): onboarding with a list
// privguard would panic on holds the project on the word-list path, quoting
// nothing, and serves it again once the list is repaired.
func TestOnboardUnusableListHoldsAndResumes(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	home := shortHome(t)
	testkit.WriteFile(t, TermsPath(home), "fixtureownerword\n")
	a := composeP(t, hub, home)
	testkit.WriteFile(t, ProjectTermsPath(home, "p"), "fixtureprojectword\xff\n")
	onboardAgain(t, a)
	if a.Onboard.Served("p") || !a.Onboard.ListsBroken("p") {
		t.Fatalf("served = %v, lists broken = %v", a.Onboard.Served("p"), a.Onboard.ListsBroken("p"))
	}
	var said []string
	for _, r := range a.Onboard.Failures("p") {
		said = append(said, r.ID+" "+r.Detail)
	}
	if all := strings.Join(said, "\n"); !strings.Contains(all, "p.terms.txt cannot be used (line 1") || strings.Contains(all, "fixtureprojectword") {
		t.Errorf("failures:\n%s", all)
	}
	testkit.WriteFile(t, ProjectTermsPath(home, "p"), "fixtureprojectword\n")
	onboardAgain(t, a)
	if !a.Onboard.Served("p") {
		t.Fatalf("repaired list: %v", failedIDs(a))
	}
}

// D-145: OB-7 reads .github/workflows on the branch the project works on: the
// tracked branch of a tracking-only project (its default branch may be behind),
// else the mirror's default branch.
func TestOnboardingReadsWorkflowsOnTrackedBranch(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	a := composeP(t, hub, shortHome(t))
	m := a.Projects[0].Mirror
	for _, c := range []struct{ tracked, want string }{{"", "main"}, {"dev/v1", "dev/v1"}} {
		hub.refs = nil
		files, err := a.onboardTarget(Config{}, "x", ops.Repo{Owner: "acme", Name: "widgets"}, m, nil, c.tracked).Workflows(context.Background())
		if err != nil || len(files) != 1 {
			t.Fatalf("tracked %q: files %v, err %v", c.tracked, files, err)
		}
		if len(hub.refs) == 0 || hub.refs[0] != c.want {
			t.Errorf("tracked %q: read at ref %v, want %q", c.tracked, hub.refs, c.want)
		}
	}
}

// test:admission-s6-noreply-only (D-681): of the former S5 and S6 only the
// non-noreply session identity is reported; the branch protection is never read
// and no report or status line speaks of it, of services or of AGENTS.md.
func TestAdmissionS6NoreplyOnly(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	hub.set("secrets.yml", scanWorkflow)
	hub.protStatus, hub.protBody = http.StatusForbidden, `{"message":"Resource not accessible by personal access token"}`
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	cfg := scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), hub.srv.URL)
	cfg.Profiles = profiles
	cfg.SessionGit.Email = "me@example.com"
	a := composeApp(t, cfg)
	report, err := a.OnboardCommand(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	// What the report says is not checked: nothing that is retired (OB-3) or
	// that S3 (OB-14) and S6 (OB-11) do check.
	_, unchecked, ok := strings.Cut(report, "尚未检查（只报告，不阻断）：")
	unchecked, _, _ = strings.Cut(unchecked, "\n")
	if !ok || !strings.Contains(unchecked, "OB-17") || slices.ContainsFunc(strings.Split(unchecked, ", "), func(id string) bool {
		return id == "OB-3" || id == "OB-11" || id == "OB-14"
	}) {
		t.Errorf("not-checked list %q", unchecked)
	}
	all := report + strings.Join(a.OnboardLines(), "\n")
	if !strings.Contains(all, "S6") || !strings.Contains(all, "noreply") {
		t.Errorf("want the S6 noreply warning:\n%s", all)
	}
	for _, gone := range []string{"S5", "分支保护", "分支规则", "AGENTS.md", "必需状态检查"} {
		if strings.Contains(all, gone) {
			t.Errorf("%q is still reported:\n%s", gone, all)
		}
	}
}

// test:onboard-token-problem-fails-ob7 (D-681): a token GitHub refuses is
// reported by OB-7, which stops the project; no other item is needed for it.
func TestOnboardTokenProblemFailsOb7(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t) // everything outside the repository answers as usual
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repos/") {
			hub.srv.Config.Handler.ServeHTTP(w, r)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"Resource not accessible by personal access token"}`)
	}))
	t.Cleanup(refused.Close)
	a := composeApp(t, scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), refused.URL))
	report := a.Onboard.Report("p")
	if !strings.Contains(report, "OB-7  未通过") || !strings.Contains(report, "读取 .github/workflows 失败") {
		t.Errorf("OB-7 does not report the refused token:\n%s", report)
	}
	if a.Onboard.Served("p") {
		t.Error("a project whose token is refused must not be served")
	}
}

// test:onboard-runs-rehearsal-first (D-425 3): `foreman onboard <p>` runs the
// rehearsal first, so the check that follows already reads its S7 record.
func TestOnboardRunsRehearsalFirst(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	profiles, err := schema.LoadEmbedded() // the admission items, S7 among them, need a language profile
	if err != nil {
		t.Fatal(err)
	}
	cfg := scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), hub.srv.URL)
	cfg.Profiles = profiles
	live := schema.Project{DefaultBranch: "main"}
	cfg.CILive = func(string) schema.Project { return live }
	a := composeApp(t, cfg)
	a.rehearseIn = func(_ context.Context, project string) (rehearse.Inputs, error) {
		in := rehearse.Inputs{Project: project, Sources: []string{cfg.Remote}, Branch: "main", Acc: rehearse.DefaultAcc(),
			CIState: func(context.Context) (string, error) { return "green", nil }}
		in.FromProject(live)
		in.L0 = []string{"true"}
		return in, nil
	}
	report, err := a.OnboardCommand(context.Background(), "p")
	if i, j := strings.Index(report, "接入演练通过"), strings.Index(report, "接入检查"); err != nil || i < 0 || j < i {
		t.Fatalf("the rehearsal report must come first, then the check report: %v %q", err, report)
	}
	if r, ok := a.Onboard.Item("p", "S7"); !ok || r.Status != onboard.ObPass {
		t.Errorf("S7 after a passing rehearsal: %+v %v", r, ok)
	}
	live.L0 = [][]string{{"make", "test"}} // D-681: a config change does not expire the passed record
	a.CheckOnboarding(context.Background())
	if r, ok := a.Onboard.Item("p", "S7"); !ok || r.Status != onboard.ObPass {
		t.Errorf("S7 after the project config changed: %+v %v", r, ok)
	}
	if status := strings.Join(a.OnboardLines(), "\n"); strings.Contains(status, "S7") {
		t.Errorf("status still warns about S7:\n%s", status)
	}
}

// test:onboard-shows-no-hygiene-item (D-681): the health record is the health
// check's alone: neither `foreman onboard`, `foreman status` nor `foreman
// config check` has an S2 item for it.
func TestOnboardShowsNoHygieneItem(t *testing.T) {
	t.Parallel()
	hub := newWorkflowHub(t)
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	cfg := scriptedConfig(shortHome(t), seedRemote(t, shortHome(t)), hub.srv.URL)
	cfg.Profiles = profiles
	a := composeApp(t, cfg)
	report, err := a.OnboardCommand(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	lines := AdmissionLines(context.Background(), cfg.Home, &schema.Effective{Projects: map[string]schema.Project{"p": {}}})
	all := report + strings.Join(a.OnboardLines(), "\n") + strings.Join(lines, "\n")
	if !strings.Contains(all, "S1") || strings.Contains(all, "S2") {
		t.Errorf("want S1 and no S2:\n%s", all)
	}
}
