package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	plstate "github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const twoServices = `
[services.scheduler]
way = "host"
repo = "acme/demo"
build = ["make", "build"]
artifacts = ["bin/scheduler"]
run = ["./bin/scheduler"]
deploy = "auto"
deploy_paths = ["scheduler/"]

[services.serve]
way = "host"
repo = "acme/demo"
build = ["make", "build"]
artifacts = ["bin/serve"]
run = ["./bin/serve"]
deploy = "auto"
deploy_paths = ["serve/"]
`

// test:live-tracks-every-service-of-a-repo (D-415): a project whose repo runs
// two services is "served" by both. A merge that touches only the second
// one's paths needs a deploy, so its requirement stays pending (never "live"
// with no deploy and no live_commit); only a merge that touches no service
// path, and the project with no service, are classified without a deploy.
func TestLiveTracksEveryServiceOfARepo(t *testing.T) {
	t.Parallel()
	clk := clock.NewFake(time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "services.toml"), []byte(twoServices), 0o600); err != nil {
		t.Fatal(err)
	}
	lr := newLiveRun(Config{Home: home, Clock: clk, Project: "demo", Repo: ops.Repo{Owner: "acme", Name: "demo"}}, st)
	for id, files := range map[string]string{
		"R-demo-1": `["serve/main.go"]`,     // the second service only
		"R-demo-2": `["scheduler/main.go"]`, // the first service only
		"R-demo-3": `["tools/x.sh"]`,        // no service path
	} {
		seed := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint, SpecVersion: 1,
			Branch: "foreman/" + id, Status: model.StatusSubmitted, Size: model.SizeS, Spec: model.Spec{Title: id}}
		if err := plstate.InsertRequirement(context.Background(), st.Work, seed); err != nil { // C-01: the sanctioned writer
			t.Fatal(err)
		}
		err := st.Work.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES (?, 'demo', '2026-12-13T02:00:00.000000000Z', ?, ?)`, id, "sha-"+id, files)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := lr.Tracker.Classify(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	err = st.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rs, err := tx.Query(`SELECT req_id, state, how FROM req_live`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id, state, how string
			if err := rs.Scan(&id, &state, &how); err != nil {
				return err
			}
			got[id] = [2]string{state, how}
		}
		return rs.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"R-demo-1": {"pending", ""}, "R-demo-2": {"pending", ""}, "R-demo-3": {"live", "no_deploy"}}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: state/how %v, want %v", id, got[id], w)
		}
	}
}
