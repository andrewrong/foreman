package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// liveRig is a foremand whose project "math-trainer" (hyphen) has the GitHub
// repo andrewrong/math_trainer, the repo of the services in services.toml
// (underscore names): the live bug of D-416.
type liveRig struct {
	t    *testing.T
	home string
	app  *App
	cfg  Config
	g    *git.Runner
	repo string // the mirror
	n    int    // commit counter: keeps every commit distinct
}

const mathServices = `
[services.math_trainer]
way = "docker"
repo = "andrewrong/math_trainer"
deploy = "auto"
`

func newLiveRig(t *testing.T, servicesToml string) *liveRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "services.toml"), []byte(servicesToml), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(context.Background(), filepath.Join(home, "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	g, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "githome"), Clock: clk, Ident: &git.Identity{Name: "t", Email: "t@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(t.TempDir(), "mirror")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Run(context.Background(), repo, "init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Home: home, Clock: clk, Project: "math-trainer", Repo: ops.Repo{Owner: "andrewrong", Name: "math_trainer"}}
	a := &App{Stores: st, Projects: []*Project{{ProjectID: "math-trainer", Mirror: session.OpenMirror(g, repo)}}}
	a.live = newLiveRun(cfg, st)
	return &liveRig{t: t, home: home, app: a, cfg: cfg, g: g, repo: repo}
}

// commit adds a commit changing file and returns its id.
func (r *liveRig) commit(file string) string {
	r.t.Helper()
	ctx := context.Background()
	r.n++
	p := filepath.Join(r.repo, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(fmt.Sprint(file, r.n)), 0o600); err != nil {
		r.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", file}} {
		if _, err := r.g.Run(ctx, r.repo, args...); err != nil {
			r.t.Fatal(err)
		}
	}
	sha, err := r.g.Line(ctx, r.repo, "rev-parse", "HEAD")
	if err != nil {
		r.t.Fatal(err)
	}
	return sha
}

// merged records what bpexec writes when the requirement's PR merges.
func (r *liveRig) merged(id, project, sha string, files ...string) {
	r.t.Helper()
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/x", Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS, Spec: model.Spec{Title: "title " + id}}
	if err := state.InsertRequirement(context.Background(), r.app.Stores.Work, req); err != nil {
		r.t.Fatal(err)
	}
	fj, _ := json.Marshal(files)
	err := r.app.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES (?, ?, '2026-12-09T08:00:00.000000000Z', ?, ?)`, id, project, sha, string(fj))
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// deployed makes the service run sha, as the keeper's current link does.
func (r *liveRig) deployed(service, sha string) {
	r.t.Helper()
	dir := filepath.Join(r.home, "services", service)
	if err := os.MkdirAll(filepath.Join(dir, "releases", sha), 0o755); err != nil {
		r.t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "current"))
	if err := os.Symlink(filepath.Join("releases", sha), filepath.Join(dir, "current")); err != nil {
		r.t.Fatal(err)
	}
}

func (r *liveRig) row(id string) (state, how, commit string) {
	r.t.Helper()
	var c sql.NullString
	err := r.app.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT state, how, live_commit FROM req_live WHERE req_id = ?`, id).Scan(&state, &how, &c)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return state, how, c.String
}

func (r *liveRig) want(id, state, how, commit string) {
	r.t.Helper()
	if s, h, c := r.row(id); s != state || h != how || c != commit {
		r.t.Errorf("%s = %s/%s/%s, want %s/%s/%s", id, s, h, c, state, how, commit)
	}
}

// test:live-mapping-by-repo (D-416): the keeper's deploy report of a service
// finds the project through the GitHub repo, not the name: project math-trainer
// and service math_trainer share only the repo. A project whose repo has no
// service is complete at merge.
func TestLiveMappingByRepo(t *testing.T) {
	r := newLiveRig(t, mathServices)
	ctx := context.Background()
	first := r.commit("src/a.go")
	second := r.commit("src/b.go")
	r.merged("R-math-trainer-1", "math-trainer", first, "src/a.go")
	r.merged("R-math-trainer-2", "math-trainer", second, "src/b.go")
	r.deployed("math_trainer", first)

	titles, err := r.app.keeperLive(ctx, "andrewrong/math_trainer", first, []string{first})
	if err != nil || len(titles) != 1 || titles[0] != "title R-math-trainer-1" {
		t.Fatalf("keeperLive = %v, %v; want the title of R-math-trainer-1", titles, err)
	}
	r.want("R-math-trainer-1", "live", "deploy", first)
	r.want("R-math-trainer-2", "pending", "", "")

	if titles, _ := r.app.keeperLive(ctx, "andrewrong/not_a_project", first, []string{first}); len(titles) != 0 {
		t.Fatalf("an unknown repo made %v live", titles)
	}
}

// test:live-reconcile-backfills-stuck (D-416): requirements stuck pending since
// before the fix go live on the first pass over the services' current
// versions: the deployed commit contains their merge in the mirror, live_commit
// is that commit, and a merge the deployed commit does not contain stays
// pending. The pass is part of the digest tick, so a restarted foremand does it.
func TestLiveReconcileBackfillsStuck(t *testing.T) {
	r := newLiveRig(t, mathServices)
	var merges []string
	for i, f := range []string{"a.go", "b.go", "c.go"} {
		sha := r.commit("src/" + f)
		merges = append(merges, sha)
		r.merged(fmt.Sprintf("R-math-trainer-%d", i+1), "math-trainer", sha, "src/"+f)
	}
	deployed := merges[1] // the service runs b; c merged after
	r.deployed("math_trainer", deployed)

	r.app.tickDigest(context.Background(), r.cfg)
	r.want("R-math-trainer-1", "live", "deploy", deployed)
	r.want("R-math-trainer-2", "live", "deploy", deployed)
	r.want("R-math-trainer-3", "pending", "", "")
}

// test:live-reconcile-every-service (D-416, D-415 leftover): a repo with two
// services is live only when every service the change deploys runs a commit
// that contains the merge; a change to one service is carried by it alone.
func TestLiveReconcileEveryService(t *testing.T) {
	r := newLiveRig(t, `
[services.web]
way = "docker"
repo = "andrewrong/math_trainer"
deploy = "auto"
deploy_paths = ["web/"]

[services.worker]
way = "docker"
repo = "andrewrong/math_trainer"
deploy = "auto"
deploy_paths = ["worker/"]
`)
	ctx := context.Background()
	both := r.commit("web/x.go")
	webOnly := r.commit("web/y.go")
	r.merged("R-math-trainer-1", "math-trainer", webOnly, "web/y.go")
	r.merged("R-math-trainer-2", "math-trainer", both, "web/x.go", "worker/x.go")

	r.deployed("web", webOnly)
	r.deployed("worker", "0000000000000000000000000000000000000000") // an older version the mirror does not know
	if err := r.app.reconcileLive(ctx, nil); err != nil {
		t.Fatal(err)
	}
	r.want("R-math-trainer-1", "live", "deploy", webOnly) // only web is deployed by it
	r.want("R-math-trainer-2", "pending", "", "")         // worker does not run it yet

	r.deployed("worker", webOnly)
	if err := r.app.reconcileLive(ctx, nil); err != nil {
		t.Fatal(err)
	}
	r.want("R-math-trainer-2", "live", "deploy", webOnly)
}
