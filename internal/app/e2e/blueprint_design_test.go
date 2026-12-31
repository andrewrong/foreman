package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:blueprint-design-reaches-sessions (D-524): the design files stored for
// a requirement reach the coder and the reviewer. Each run directory gets the
// files byte for byte, and both contexts name them with the render command of
// the configured headless shell.
func TestBlueprintDesignReachesSessions(t *testing.T) {
	t.Parallel()
	blueprintRender(t, true)
}

// test:headless-shell-without-design (D-712): a requirement with no attached
// design still tells its sessions how to use the configured headless shell and
// never to start the system Chrome.
func TestHeadlessShellWithoutDesign(t *testing.T) {
	t.Parallel()
	blueprintRender(t, false)
}

// blueprintRender runs one blueprint requirement to done with a headless shell
// configured and checks what its sessions were told.
func blueprintRender(t *testing.T, design bool) {
	t.Helper()
	q := NewScriptQueue(t)
	q.Push(api.RoleCoder, CoderCommits("implement Sum", map[string]string{"sum.go": SumGo, "sum_test.go": SumTst}))
	shellDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(shellDir, "chrome-headless-shell")
	f, a, clk, _ := WorldTuned(t, q, func(c *app.Config) {
		c.HeadlessShell = shell
		c.OnTransition = func(string, state.Event, state.Outcome) {}
	})
	png := "\x89PNG\r\n\x1a\nscreenshot bytes"
	store := filepath.Join(f.Home, "attach", ReqID)
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "home.png"), []byte(png), 0o600); err != nil {
		t.Fatal(err)
	}
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "add Sum", Goal: "Sum adds two ints", Change: []string{"sum.go"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When Sum(1,2) is called the system shall return 3",
				Verify: model.VerifyTest, VerifyDetail: "go test ./...", SandboxOK: true}},
			Design: []model.Design{{Path: "design/home.png", Note: "home page at 1280x800"}}}}
	if !design {
		req.Spec.Design = nil
	}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
	contexts, files := map[string]string{}, map[string]string{}
	collect := CollectContexts(f, contexts)
	var st string
	for tick := 1; tick <= 200 && st != "done"; tick++ {
		clk.Advance(5 * time.Second)
		if _, err := a.Sched.Tick(context.Background()); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
		a.Sched.WaitSessions()
		collect()
		ms, _ := filepath.Glob(filepath.Join(f.Home, "runs", "*", "design", "*"))
		for _, m := range ms {
			if b, err := os.ReadFile(m); err == nil {
				files[m] = string(b)
			}
		}
		Query(t, a, `SELECT COALESCE(json_extract(bp, '$.state'), 'drafted') FROM requirements WHERE id = 'R-m1'`, &st)
	}
	if st != "done" {
		var bp string
		Query(t, a, `SELECT COALESCE(CAST(bp AS TEXT),'') FROM requirements WHERE id = 'R-m1'`, &bp)
		t.Fatalf("blueprint state %q, want done: %s", st, bp)
	}
	var coder, reviewer string
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'coder' ORDER BY length(id), id LIMIT 1`, &coder)
	Query(t, a, `SELECT id FROM runs WHERE req_id = 'R-m1' AND role = 'reviewer' ORDER BY length(id), id LIMIT 1`, &reviewer)
	for _, run := range []string{coder, reviewer} {
		if !design {
			wantSection(t, run, contexts[run], "Headless browser", shell+" --no-sandbox --single-process", "one context per launch", "Never start the system Chrome")
			continue
		}
		path := filepath.Join(f.Home, "runs", run, "design", "home.png")
		if files[path] != png {
			t.Errorf("run %s: design file %s = %q, want the stored screenshot", run, path, files[path])
		}
		wantSection(t, run, contexts[run], "Design attachments", path, "home page at 1280x800", shell, "--screenshot=")
	}
}

func wantSection(t *testing.T, run, context, name string, wants ...string) {
	t.Helper()
	sec := Sections(context)[name]
	for _, want := range wants {
		if !strings.Contains(sec, want) {
			t.Errorf("run %s: %s section lacks %q:\n%s", run, name, want, sec)
		}
	}
}
