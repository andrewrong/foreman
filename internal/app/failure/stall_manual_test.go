package failure

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A merged requirement whose services deploy by hand is the owner's to deploy:
// the main window may not, so it is told to the owner and never to the window.
func TestStallManualDeployLiveGoesToOwner(t *testing.T) {
	r := newStallRig(t)
	var gotFiles []string
	r.s.ManualDeploy = func(project string, files []string) []string {
		gotFiles = files
		if project == "demo" {
			return []string{"pi_lab"}
		}
		return nil
	}
	r.req("R-demo-1", `{"state":"done"}`, "[]")
	r.exec(`INSERT INTO req_live (req_id, project, merged_at, state, files) VALUES ('R-demo-1', 'demo', ?, 'pending', '["cmd/x.go"]')`,
		r.clk.Now().UTC().Format(time.RFC3339Nano))
	ctx := context.Background()
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(ctx)
	if len(r.mainTxt) != 0 {
		t.Fatalf("the main window must not be told of a manual deploy: %q", r.mainTxt)
	}
	if len(r.owner) != 1 || !strings.Contains(r.owner[0], "R-demo-1") || !strings.Contains(r.owner[0], "pi_lab") || !strings.Contains(r.owner[0], "手动部署") {
		t.Fatalf("owner notice = %q", r.owner)
	}
	if len(gotFiles) != 1 || gotFiles[0] != "cmd/x.go" {
		t.Fatalf("the merged files reach the deploy-mode lookup: %q", gotFiles)
	}
	// Not repeated: not on the next tick, and not as the later reminder either.
	r.s.Tick(ctx)
	r.clk.Advance(13 * time.Hour)
	r.s.Tick(ctx)
	if len(r.owner) != 1 || len(r.mainTxt) != 0 {
		t.Fatalf("told again: owner %q main %q", r.owner, r.mainTxt)
	}
}

// An automatic deploy that did not happen stays foreman's problem.
func TestStallAutoDeployLiveStaysWithMain(t *testing.T) {
	r := newStallRig(t)
	r.s.ManualDeploy = func(string, []string) []string { return nil }
	r.req("R-demo-1", `{"state":"done"}`, "[]")
	r.exec(`INSERT INTO req_live (req_id, project, merged_at, state) VALUES ('R-demo-1', 'demo', ?, 'pending')`,
		r.clk.Now().UTC().Format(time.RFC3339Nano))
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 || len(r.owner) != 0 {
		t.Fatalf("main %q owner %q", r.mainTxt, r.owner)
	}
}

// liveRig merges R-demo-1 at the rig's now with the lookup of deploy windows
// given: a commit waiting for the keeper's deploy window is not told while the
// window is closed, and the grace runs from the window's opening (D-438).
func liveRig(t *testing.T, from func(now time.Time) time.Time) *stallRig {
	t.Helper()
	r := newStallRig(t)
	r.s.DeployFrom = func(project string, files []string, now time.Time) time.Time {
		if project != "demo" || len(files) != 1 || files[0] != "cmd/x.go" {
			t.Errorf("lookup for %q %q", project, files)
		}
		return from(now)
	}
	r.req("R-demo-1", `{"state":"done"}`, "[]")
	r.exec(`INSERT INTO req_live (req_id, project, merged_at, state, files) VALUES ('R-demo-1', 'demo', ?, 'pending', '["cmd/x.go"]')`,
		r.clk.Now().UTC().Format(time.RFC3339Nano))
	return r
}

func TestStallLiveWaitingForDeployWindowIsNotTold(t *testing.T) {
	merged := time.Time{}
	var r *stallRig
	opens := func(time.Time) time.Time { return merged.Add(5 * time.Hour) } // closed until then
	r = liveRig(t, opens)
	merged = r.clk.Now()
	ctx := context.Background()
	r.clk.Advance(4 * time.Hour) // well past the grace, still outside the window
	r.s.Tick(ctx)
	r.s.Tick(ctx)
	if len(r.mainTxt) != 0 || len(r.owner) != 0 {
		t.Fatalf("told while the window is closed: main %q owner %q", r.mainTxt, r.owner)
	}
}

func TestStallLiveUndeployedAfterWindowOpensAndGraceIsTold(t *testing.T) {
	var merged time.Time
	var r *stallRig
	// the window opened 5h after the merge and is open since
	opens := func(now time.Time) time.Time { return merged.Add(5 * time.Hour) }
	r = liveRig(t, opens)
	merged = r.clk.Now()
	ctx := context.Background()
	r.clk.Advance(5*time.Hour + 30*time.Minute) // open for 30 min: inside the grace
	r.s.Tick(ctx)
	if len(r.mainTxt) != 0 {
		t.Fatalf("told before the grace after the opening ran out: %q", r.mainTxt)
	}
	r.clk.Advance(45 * time.Minute) // open for 75 min: grace (1h) passed
	r.s.Tick(ctx)
	if len(r.mainTxt) != 1 || !strings.Contains(r.mainTxt[0], "R-demo-1") || !strings.Contains(r.mainTxt[0], "还没在服务里运行") {
		t.Fatalf("main notes = %q", r.mainTxt)
	}
}

func TestStallLiveWithoutWindowIsToldAsBefore(t *testing.T) {
	r := liveRig(t, func(time.Time) time.Time { return time.Time{} })
	r.clk.Advance(2 * time.Hour)
	r.s.Tick(context.Background())
	if len(r.mainTxt) != 1 {
		t.Fatalf("main notes = %q", r.mainTxt)
	}
}
