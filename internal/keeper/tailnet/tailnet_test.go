package tailnet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// fakeTool stands in for tailnet-serve: `status` prints the table the real tool
// prints (STATE NAME PORT BACKEND DETAIL), the other verbs are recorded.
type fakeTool struct {
	rows  map[string]string // service name -> its STATE column; absent: no row
	calls []string
	fail  map[string]error // verb -> error
}

func (f *fakeTool) Run(_ context.Context, tool string, args ...string) (string, error) {
	f.calls = append(f.calls, tool+" "+strings.Join(args, " "))
	verb := args[0]
	if err := f.fail[verb]; err != nil {
		return "tool says no", err
	}
	if verb == "status" {
		out := "tailscale 1.106.4 on host.example.ts.net\n\nSTATE      NAME  PORT   BACKEND  DETAIL\n"
		for name, state := range f.rows {
			out += state + "  " + name + "  28080  up  detail\n"
		}
		out += "UNMANAGED  -     9999   -        serves http -> http://127.0.0.1:9999\n\nno drift\n"
		return out, nil
	}
	return "", nil
}

// mutating are the calls that change anything.
func (f *fakeTool) mutating() []string {
	var out []string
	for _, c := range f.calls {
		if !strings.Contains(c, " status") {
			out = append(out, c)
		}
	}
	return out
}

type rig struct {
	t     *testing.T
	clk   *clock.Fake
	tool  *fakeTool
	notes []string
	logs  []string
	r     *Reconciler
	svc   *services.Service
}

func newRig(t *testing.T) *rig {
	t.Helper()
	g := &rig{t: t, clk: clock.NewFake(time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)), tool: &fakeTool{rows: map[string]string{}}}
	g.r = &Reconciler{Clock: g.clk, Run: g.tool,
		Note: func(s string) { g.notes = append(g.notes, s) }, Log: func(s string) { g.logs = append(g.logs, s) }}
	g.svc = &services.Service{Name: "web", Dir: t.TempDir(),
		Tailnet: services.Tailnet{On: true, Proto: "https", Port: 28080, Tool: "/opt/tailnet-serve"}}
	return g
}

func (g *rig) deployed(sha string) {
	g.t.Helper()
	run := filepath.Join(g.svc.Dir, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "good"), []byte(sha), 0o600); err != nil {
		g.t.Fatal(err)
	}
}

func (g *rig) poll() { g.r.Poll(context.Background(), []*services.Service{g.svc}) }

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// test:tailnet-deploy-registers-then-ups (D-511): after a deploy settles
// (run/good written) a service with no registry entry is registered with the
// configured port and proto and then brought up, through the configured tool.
func TestTailnetDeployRegistersThenUps(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.deployed("aaa1111")
	g.poll()
	wantCalls(t, g.tool.mutating(),
		"/opt/tailnet-serve register web --port 28080 --proto https",
		"/opt/tailnet-serve up web")
	if len(g.notes) != 0 {
		t.Errorf("notes %q", g.notes)
	}
}

// test:tailnet-deploy-ups-present-enabled (D-511): an entry that is present and
// enabled is never registered again (register would overwrite it); it is brought
// up only when its mapping is missing, and left alone when it is already on.
func TestTailnetDeployUpsPresentEnabled(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.tool.rows["web"] = "MISSING"
	g.deployed("aaa1111")
	g.poll()
	wantCalls(t, g.tool.mutating(), "/opt/tailnet-serve up web")

	g = newRig(t)
	g.tool.rows["web"] = "ON"
	g.deployed("aaa1111")
	g.poll()
	wantCalls(t, g.tool.mutating())
}

// test:tailnet-owner-disabled-left-alone (D-511): an entry the owner disabled is
// neither re-registered nor brought up, and keeper says so once in its log, not
// on every pass.
func TestTailnetOwnerDisabledLeftAlone(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.tool.rows["web"] = "OFF"
	g.deployed("aaa1111")
	g.poll()
	g.clk.Advance(10 * time.Minute)
	g.poll()
	g.deployed("bbb2222") // a second deploy does not re-enable it either
	g.poll()
	wantCalls(t, g.tool.mutating())
	if len(g.logs) != 1 || !strings.Contains(g.logs[0], "web") || !strings.Contains(g.logs[0], "disabled") {
		t.Errorf("want one log line naming web as disabled, got %q", g.logs)
	}
	if len(g.notes) != 0 {
		t.Errorf("notes %q", g.notes)
	}
}

// test:tailnet-off-service-untouched (D-511): a service that does not turn
// tailnet on never causes a call to the tool.
func TestTailnetOffServiceUntouched(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.svc.Tailnet.On = false
	g.deployed("aaa1111")
	g.poll()
	wantCalls(t, g.tool.calls)
}

// test:tailnet-drift-heals-missing-mapping (D-511): on the periodic pass a
// mapping that went missing is brought up again, at most once per DriftEvery of
// the clock; a pass inside the interval does not even ask the tool.
func TestTailnetDriftHealsMissingMapping(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.tool.rows["web"] = "ON"
	g.deployed("aaa1111")
	g.poll()
	wantCalls(t, g.tool.mutating())

	g.tool.rows["web"] = "MISSING" // tailscale serve was reset behind keeper's back
	g.clk.Advance(30 * time.Second)
	n := len(g.tool.calls)
	g.poll()
	if len(g.tool.calls) != n {
		t.Fatalf("a pass inside the interval called the tool: %q", g.tool.calls[n:])
	}
	g.clk.Advance(DefaultDriftEvery)
	g.poll()
	wantCalls(t, g.tool.mutating(), "/opt/tailnet-serve up web")
}

// test:tailnet-next-deploy-reconciles-at-once (D-511): a new run/good is a
// deploy that settled, and it is reconciled on the next pass even inside the
// drift interval.
func TestTailnetNextDeployReconcilesAtOnce(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.tool.rows["web"] = "ON"
	g.deployed("aaa1111")
	g.poll()
	g.tool.rows["web"] = "MISSING"
	g.deployed("bbb2222")
	g.clk.Advance(time.Second)
	g.poll()
	wantCalls(t, g.tool.mutating(), "/opt/tailnet-serve up web")
}

// test:tailnet-failure-goes-to-note-mailbox (D-511): a failed register or up is
// a note for the main window naming the command and what the tool printed,
// never an owner notice, and it is repeated at most once per NoteEvery however
// often the pass retries.
func TestTailnetFailureGoesToNoteMailbox(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	g.tool.fail = map[string]error{"register": errors.New("exit status 2")}
	g.deployed("aaa1111")
	g.poll()
	if len(g.notes) != 1 {
		t.Fatalf("notes %q", g.notes)
	}
	for _, want := range []string{"web", "register web --port 28080 --proto https", "exit status 2", "tool says no"} {
		if !strings.Contains(g.notes[0], want) {
			t.Errorf("note %q lacks %q", g.notes[0], want)
		}
	}
	for range 5 { // five retries inside the note interval
		g.clk.Advance(DefaultDriftEvery)
		g.poll()
	}
	if len(g.notes) != 1 {
		t.Fatalf("retries repeated the note: %q", g.notes)
	}
	if n := strings.Count(strings.Join(g.tool.calls, "\n"), "register web"); n < 2 {
		t.Errorf("the pass should keep retrying quietly, register called %d times", n)
	}
	g.clk.Advance(DefaultNoteEvery)
	g.poll()
	if len(g.notes) != 2 {
		t.Fatalf("a still-failing service is mentioned again after NoteEvery: %q", g.notes)
	}
	g.tool.fail = nil // the tool recovers: no more notes, the mapping is up
	g.clk.Advance(DefaultDriftEvery)
	g.poll()
	if len(g.notes) != 2 {
		t.Errorf("notes %q", g.notes)
	}
	if got := g.tool.mutating(); got[len(got)-1] != "/opt/tailnet-serve up web" {
		t.Errorf("last call %q", got)
	}
}
