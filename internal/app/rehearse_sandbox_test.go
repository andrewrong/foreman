package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

// fakeSrt stands in for the srt binary the launcher execs: `srt --settings
// <file> -- argv...`. Like the real one it refuses loopback binds unless the
// settings written from the project's access table allow them.
const fakeSrt = `#!/bin/sh
settings=$2
shift 3
grep -Eq '"allowLocalBinding": *true' "$settings" || export FAKE_SANDBOX_NO_BIND=1
exec "$@"
`

// bindTest is the project's test: it needs a loopback bind, which the fake
// sandbox refuses the way the real one does (the log is the one a project's
// go test printed in the srt sandbox).
const bindTest = `package p

import (
	"os"
	"testing"
)

func TestListen(t *testing.T) {
	if os.Getenv("FAKE_SANDBOX_NO_BIND") != "" {
		t.Fatal("listen tcp 127.0.0.1:0: bind: operation not permitted")
	}
}
`

// test:rehearsal-runs-l0-in-project-sandbox (D-464): the rehearsal's L0 runs
// under the launcher and the access table the pre-dispatch self-check uses, so
// an L0 that needs a loopback bind fails it without access.local_bind (the
// failure names that setting) and passes it with the setting.
func TestRehearsalRunsL0InProjectSandbox(t *testing.T) {
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	run := func(localBind bool) string {
		hub := newWorkflowHub(t)
		home := shortHome(t)
		srt := filepath.Join(home, "fake-srt")
		if err := os.WriteFile(srt, []byte(fakeSrt), 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := Config{Home: home, Project: "p", Remote: seedRemoteFiles(t, shortHome(t), map[string]string{"go.mod": "module example.test/p\n\ngo 1.21\n", "p.go": "package p\n", "p_test.go": bindTest}), Repo: ops.Repo{Owner: "acme", Name: "widgets"},
			GitHubBase: hub.srv.URL, GitHubToken: "test-token", Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), Harness: "scripted",
			Models:     map[string]string{},
			SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
			Path:       wsgit.SystemPath(), Ledger: ledger.New(), Profiles: profiles,
			SrtPath: srt, LocalBind: localBind}
		a, err := Compose(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		report, err := a.OnboardRehearse(context.Background(), "p")
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	without := run(false)
	if !strings.Contains(without, "[失败] 基线演练") || !strings.Contains(without, "access.local_bind") {
		t.Errorf("without access.local_bind the L0 step must fail and name the setting:\n%s", without)
	}
	if with := run(true); !strings.Contains(with, "[通过] 基线演练") {
		t.Errorf("with access.local_bind the L0 step must pass:\n%s", with)
	}
}
