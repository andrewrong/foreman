package shipci

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// githubFake is the minimal slice of the GitHub API the ship CI wait uses.
type githubFake struct {
	srv    *httptest.Server
	reruns atomic.Int32
	log    string // of the failed job
}

func newGithubFake(t *testing.T) *githubFake {
	t.Helper()
	f := &githubFake{log: "noise\n--- FAIL: TestBoom (0.00s)\nmore noise\nFAIL\tfoo\t0.1s\n"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("branch") != "ci/dev" {
			t.Errorf("runs queried for branch %q", r.URL.Query().Get("branch"))
		}
		fmt.Fprint(w, `{"workflow_runs":[
		 {"id":11,"name":"test","event":"push","status":"completed","conclusion":"failure","run_number":8,"run_attempt":1,"head_sha":"abc","created_at":"2026-12-03T10:00:00Z"},
		 {"id":12,"name":"lint","event":"push","status":"completed","conclusion":"success","run_number":9,"run_attempt":1,"head_sha":"abc","created_at":"2026-12-03T10:00:00Z"}]}`)
	})
	mux.HandleFunc("POST /repos/o/r/actions/runs/11/rerun-failed-jobs", func(w http.ResponseWriter, _ *http.Request) {
		f.reruns.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("GET /repos/o/r/actions/runs/11/jobs", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"jobs":[{"id":5,"name":"go test","conclusion":"failure"},{"id":6,"name":"vet","conclusion":"success"}]}`)
	})
	mux.HandleFunc("GET /repos/o/r/actions/jobs/5/logs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.srv.URL+"/blob/5", http.StatusFound)
	})
	mux.HandleFunc("GET /blob/5", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, f.log)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// test:ship-forge-ci (D-267): the REST adapter lists only runs of the
// configured workflow with number, attempt and creation time, reruns the failed
// jobs of a run, and reads the failure lines of a failed job through the log
// redirect.
func TestShipForgeCi(t *testing.T) {
	f := newGithubFake(t)
	c := client.New(client.Config{BaseURL: f.srv.URL, Token: "t", Meters: meter.NewStore(), Clock: clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))})
	ci := CI{Client: c, Owner: "o", Repo: "r", Workflow: "test"}
	ctx := context.Background()
	runs, err := ci.Runs(ctx, "ci/dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != 11 || runs[0].Number != 8 || runs[0].Attempt != 1 || runs[0].SHA != "abc" || runs[0].Created.IsZero() || runs[0].Event != "push" {
		t.Fatalf("runs = %+v", runs)
	}
	if err := ci.Rerun(ctx, 11); err != nil || f.reruns.Load() != 1 {
		t.Fatalf("rerun err=%v count=%d", err, f.reruns.Load())
	}
	logs, err := ci.FailedLogs(ctx, 11)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "go test") || !strings.Contains(joined, "TestBoom") || strings.Contains(joined, "noise") {
		t.Errorf("logs = %q", joined)
	}
}
