package volume

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/procid"
)

// denyProbe is a Probe whose paths can be switched between a TCC denial
// (EPERM, what macOS returns for a denied volume) and plain access.
type denyProbe struct {
	mu     sync.Mutex
	denied map[string]error
	seen   []string
}

func (d *denyProbe) set(path string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.denied == nil {
		d.denied = map[string]error{}
	}
	if err == nil {
		delete(d.denied, path)
		return
	}
	d.denied[path] = err
}

func (d *denyProbe) probe(path string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen = append(d.seen, path)
	return d.denied[path]
}

var errEperm = &os.PathError{Op: "open", Path: "/vol", Err: syscall.EPERM}

type volRig struct {
	v     *Monitor
	p     *denyProbe
	clk   *clock.Fake
	mu    sync.Mutex
	notes []string
	loss  []Loss
}

func newVolRig(t *testing.T) *volRig {
	t.Helper()
	r := &volRig{p: &denyProbe{}, clk: clock.NewFake(time.Date(2026, 12, 20, 9, 49, 45, 0, time.UTC))}
	r.v = &Monitor{
		Paths: func() []string { return []string{"/vol/home", "/vol/proj"} },
		Probe: r.p.probe, Clock: r.clk,
		Evidence: func(_ context.Context, l Loss) { r.mu.Lock(); r.loss = append(r.loss, l); r.mu.Unlock() },
		Note: func(_ context.Context, s string) error {
			r.mu.Lock()
			r.notes = append(r.notes, s)
			r.mu.Unlock()
			return nil
		},
	}
	return r
}

// test:volume-loss-confirmed-by-direct-probe (D-542 1): an EPERM a session
// reported is volume loss only when the foreman process itself is denied too.
func TestVolumeLossConfirmedByDirectProbe(t *testing.T) {
	r := newVolRig(t)
	r.p.set("/vol/home", errEperm)
	if !r.v.Confirm(context.Background(), "/vol/proj/a.go", "open") {
		t.Fatal("a denied volume was not confirmed")
	}
	if !r.v.Held() {
		t.Fatal("dispatch is not held while the volume is lost")
	}
	r.v.Wait()
	if len(r.loss) != 1 || r.loss[0].Path != "/vol/home" || !r.loss[0].At.Equal(r.clk.Now()) {
		t.Fatalf("evidence request = %+v, want one loss naming the probed path at the detection time", r.loss)
	}
	if !strings.Contains(strings.Join(r.p.seen, " "), "/vol/proj/a.go") {
		t.Errorf("the failing path itself was not probed: %v", r.p.seen)
	}
}

// test:volume-sandbox-eperm-is-not-volume-loss (D-542 1): the same EPERM text
// inside the sandbox (the .vscode write of D-545) while the process outside
// reads everything is an ordinary sandbox refusal.
func TestVolumeSandboxEpermIsNotVolumeLoss(t *testing.T) {
	r := newVolRig(t)
	if r.v.Confirm(context.Background(), "/vol/proj/.vscode/settings.json", "open") {
		t.Fatal("a sandbox-only refusal was declared volume loss")
	}
	if r.v.Held() {
		t.Fatal("dispatch held without a loss")
	}
	r.v.Wait()
	if len(r.loss) != 0 || len(r.notes) != 0 {
		t.Fatalf("evidence or notes for a non-loss: %v %v", r.loss, r.notes)
	}
	// A missing path or a plain mode-bit refusal is not a TCC denial either.
	r.p.set("/vol/home", os.ErrNotExist)
	r.p.set("/vol/proj", &os.PathError{Op: "open", Path: "/vol/proj", Err: syscall.EACCES})
	if r.v.Confirm(context.Background(), "/vol/proj/x", "open") {
		t.Fatal("ENOENT/EACCES taken for volume loss")
	}
}

// test:volume-periodic-probe-detects-loss (D-542 1, 4): no failing run is needed;
// the loop's probe sees the denial, is rate limited by the injected clock, and
// recovery needs two good probes in a row so a flapping volume does not resume.
func TestVolumePeriodicProbeDetectsLoss(t *testing.T) {
	r := newVolRig(t)
	ctx := context.Background()
	r.v.Tick(ctx)
	if r.v.Held() {
		t.Fatal("held while everything is readable")
	}
	r.p.set("/vol/home", errEperm)
	r.v.Tick(ctx) // inside the interval: not probed again
	if r.v.Held() {
		t.Fatal("probe ran before its interval elapsed")
	}
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	if !r.v.Held() {
		t.Fatal("denial not detected by the periodic probe")
	}
	r.p.set("/vol/home", nil)
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	if !r.v.Held() {
		t.Fatal("resumed after a single good probe")
	}
	r.p.set("/vol/home", errEperm) // flaps back
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	r.p.set("/vol/home", nil)
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	if !r.v.Held() {
		t.Fatal("a flap did not reset the stable count")
	}
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	if r.v.Held() {
		t.Fatal("still held after two good probes in a row")
	}
	r.v.Wait()
	if len(r.loss) != 1 {
		t.Fatalf("evidence requested %d times for one episode, want 1", len(r.loss))
	}
}

// test:volume-note-only-when-not-healed (D-542 5): a loss that heals leaves no
// note; one that outlasts the give-up time leaves exactly one, naming what the
// owner may have to do. Foreman itself never sends to the owner.
func TestVolumeNoteOnlyWhenNotHealed(t *testing.T) {
	r := newVolRig(t)
	ctx := context.Background()
	r.p.set("/vol/home", errEperm)
	r.v.Confirm(ctx, "/vol/home/x", "open")
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	if len(r.notes) != 0 {
		t.Fatalf("note before the give-up time: %v", r.notes)
	}
	r.clk.Advance(volumeGiveUp)
	r.v.Tick(ctx)
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	r.v.Wait()
	if len(r.notes) != 1 {
		t.Fatalf("notes = %d, want exactly 1: %v", len(r.notes), r.notes)
	}
	for _, want := range []string{"/vol/home", "restart", "不会改动权限"} {
		if !strings.Contains(r.notes[0], want) {
			t.Errorf("note lacks %q: %s", want, r.notes[0])
		}
	}
}

// test:volume-evidence-saved (D-542 2): the file holds the time, path, operation,
// the foreman processes with executable state and the tccd/sandboxd log.
func TestVolumeEvidenceSaved(t *testing.T) {
	dir := t.TempDir()
	exists := map[string]bool{"/rel/old/foreman": false, "/rel/new/foreman": true}
	e := &Evidence{
		Dir: dir, Clock: clock.NewFake(time.Date(2026, 12, 20, 9, 49, 45, 0, time.UTC)),
		Procs: func() ([]procid.Proc, error) {
			return []procid.Proc{{Pid: 11, Exe: "/rel/old/foreman"}, {Pid: 12, Exe: "/rel/new/foreman"}, {Pid: 13, Exe: "/usr/bin/vim"}}, nil
		},
		Exists: func(p string) bool { return exists[p] },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "log" || !strings.Contains(strings.Join(args, " "), "tccd") || !strings.Contains(strings.Join(args, " "), "sandboxd") {
				t.Errorf("unexpected command %s %v", name, args)
			}
			return []byte("09:49:45.056 sandboxd denied RemovableVolumes for foreman\n"), nil
		},
	}
	at := time.Date(2026, 12, 20, 9, 49, 45, 0, time.UTC)
	e.Collect(context.Background(), Loss{At: at, Path: "/vol/home/x", Op: "open"})
	files, _ := filepath.Glob(filepath.Join(dir, "volume-loss-*.txt"))
	if len(files) != 1 {
		t.Fatalf("evidence files = %v", files)
	}
	raw, _ := os.ReadFile(files[0])
	got := string(raw)
	for _, want := range []string{"2026-12-20T09:49:45Z", "/vol/home/x", "open", "pid 11 /rel/old/foreman (executable file MISSING)", "pid 12 /rel/new/foreman (executable file exists)", "sandboxd denied RemovableVolumes"} {
		if !strings.Contains(got, want) {
			t.Errorf("evidence lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "vim") {
		t.Errorf("a non-foreman process was listed:\n%s", got)
	}
}

// test:volume-evidence-bounded-and-pruned (D-542 2): size and file count are capped.
func TestVolumeEvidenceBoundedAndPruned(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	big := strings.Repeat("tccd line of the log\n", 100_000)
	e := &Evidence{Dir: dir, Clock: clk,
		Procs: func() ([]procid.Proc, error) { return nil, nil },
		Run:   func(context.Context, string, ...string) ([]byte, error) { return []byte(big + "LAST LINE\n"), nil },
	}
	for i := 0; i < evidenceKeep+3; i++ {
		e.Collect(context.Background(), Loss{At: clk.Now(), Path: "/vol", Op: "open"})
		clk.Advance(time.Minute)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "volume-loss-*.txt"))
	if len(files) != evidenceKeep {
		t.Fatalf("kept %d files, want the newest %d: %v", len(files), evidenceKeep, files)
	}
	fi, _ := os.Stat(files[len(files)-1])
	if fi.Size() > evidenceLogBytes+(16<<10) {
		t.Fatalf("one evidence file is %d bytes, bound is the log cap plus a small header", fi.Size())
	}
	raw, _ := os.ReadFile(files[len(files)-1])
	if !strings.Contains(string(raw), "LAST LINE") {
		t.Error("the cut log lost its newest lines")
	}
}

// test:volume-evidence-failure-does-not-block-recovery (D-542 2): a collector
// that cannot write, list processes or run log neither panics nor holds the
// loss open.
func TestVolumeEvidenceFailureDoesNotBlockRecovery(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Evidence{Dir: filepath.Join(blocked, "sub"), Clock: clock.NewFake(time.Unix(1_800_000_000, 0)),
		Procs: func() ([]procid.Proc, error) { return nil, errors.New("ps failed") },
		Run:   func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no log") },
	}
	r := newVolRig(t)
	r.v.Evidence = e.Collect
	ctx := context.Background()
	r.p.set("/vol/home", errEperm)
	r.v.Confirm(ctx, "/vol/home", "open")
	r.v.Wait()
	r.p.set("/vol/home", nil)
	for i := 0; i < 2; i++ {
		r.clk.Advance(volumeEvery)
		r.v.Tick(ctx)
	}
	if r.v.Held() {
		t.Fatal("a failing evidence collector kept dispatch held")
	}
}

// test:volume-denied-database-keeps-probing-and-resumes (D-542 3, 5): the daemon's
// own home and work.db answer EPERM. It saves evidence into a directory off the
// volume, keeps probing at the set pace (no spin), retries the main-window note
// until one write succeeds, and lets dispatch go once access is back.
func TestVolumeDeniedDatabaseKeepsProbingAndResumes(t *testing.T) {
	dir := t.TempDir()
	r := newVolRig(t)
	e := &Evidence{Dir: dir, Clock: r.clk,
		Procs: func() ([]procid.Proc, error) { return nil, nil },
		Run:   func(context.Context, string, ...string) ([]byte, error) { return []byte("tccd denied\n"), nil },
	}
	r.v.Evidence = e.Collect
	dbDenied, attempts := true, 0
	r.v.Note = func(_ context.Context, s string) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		attempts++
		if dbDenied {
			return &os.PathError{Op: "open", Path: "work.db", Err: syscall.EPERM}
		}
		r.notes = append(r.notes, s)
		return nil
	}
	ctx := context.Background()
	r.p.set("/vol/home", errEperm)
	r.p.set("/vol/proj", errEperm)
	if !r.v.Confirm(ctx, "/vol/home/work.db", "open") {
		t.Fatal("loss not confirmed")
	}
	r.v.Wait()
	if files, _ := filepath.Glob(filepath.Join(dir, "volume-loss-*.txt")); len(files) != 1 {
		t.Fatalf("evidence files = %v", files)
	}
	probes := len(r.p.seen)
	r.clk.Advance(volumeGiveUp)
	for i := 0; i < 3; i++ { // many ticks inside one probe interval must not probe again
		r.v.Tick(ctx)
	}
	r.v.Wait()
	if got := len(r.p.seen) - probes; got != 2 {
		t.Fatalf("%d probes for ticks inside one interval, want one round of 2 (no spin)", got)
	}
	for i := 0; i < 3; i++ { // the database stays denied: the note is retried, not given up
		r.clk.Advance(volumeEvery)
		r.v.Tick(ctx)
		r.v.Wait()
	}
	if attempts < 2 || len(r.notes) != 0 || !r.v.Held() {
		t.Fatalf("attempts=%d notes=%v held=%v: want retries, no note yet, still held", attempts, r.notes, r.v.Held())
	}
	dbDenied = false
	r.clk.Advance(volumeEvery)
	r.v.Tick(ctx)
	r.v.Wait()
	if len(r.notes) != 1 {
		t.Fatalf("notes = %v, want exactly one once the database is writable", r.notes)
	}
	r.p.set("/vol/home", nil)
	r.p.set("/vol/proj", nil)
	for i := 0; i < 2; i++ {
		r.clk.Advance(volumeEvery)
		r.v.Tick(ctx)
	}
	if r.v.Held() {
		t.Fatal("dispatch still held after access returned")
	}
}

// test:volume-session-end-needs-direct-probe (D-542 1): a session stream that
// ends on "operation not permitted" is volume loss only when the daemon's own
// probe is denied; the refused path goes to the probe and to the evidence.
func TestVolumeSessionEndNeedsDirectProbe(t *testing.T) {
	r := newVolRig(t)
	runDir := t.TempDir()
	line := "{\"result\":\"cat: /vol/home/x.go: Operation not permitted\"}\n"
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, ok := r.v.SessionEnd(ctx, runDir); ok {
		t.Fatal("a refusal only inside the sandbox was taken for volume loss")
	}
	r.p.set("/vol/home", errEperm)
	why, ok := r.v.SessionEnd(ctx, runDir)
	r.v.Wait()
	if !ok || !strings.Contains(why, "/vol/home/x.go") || len(r.loss) != 1 {
		t.Fatalf("why=%q ok=%v evidence=%v", why, ok, r.loss)
	}
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "stdout.log"), []byte("{\"result\":\"all good\"}\n"), 0o600)
	r2 := newVolRig(t)
	r2.p.set("/vol/home", errEperm)
	if _, ok := r2.v.SessionEnd(ctx, other); ok || len(r2.p.seen) != 0 {
		t.Fatalf("a session without a refusal probed the volume: ok=%v seen=%v", ok, r2.p.seen)
	}
	// While the loss lasts, a genuine failure (no refusal in its text) is not
	// taken for the loss: it must reach the step, not be requeued.
	if _, ok := r.v.Refused(ctx, "--- FAIL: TestPrice (0.00s)\n    price_test.go:12: got 3, want 4"); ok {
		t.Fatal("a plain test failure during a loss was taken for volume loss")
	}
	if _, ok := r.v.Refused(ctx, "open /vol/home/y.go: operation not permitted"); !ok {
		t.Fatal("a refusal during a loss was not taken for volume loss")
	}
}
