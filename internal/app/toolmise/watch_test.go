package toolmise

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// events is one ordered log the fakes share, so a test can assert the order
// install -> hook -> table.
type events struct {
	mu sync.Mutex
	l  []string
}

func (e *events) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.l = append(e.l, s)
}

func (e *events) all() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.l...)
}

type fakeMise struct {
	ev         *events
	latest     map[string]string
	installErr map[string]error
	hang       bool          // Install blocks until its context ends
	entered    chan struct{} // closed when a hanging Install has started
}

func (m *fakeMise) Latest(_ context.Context, tool string) (string, error) {
	m.ev.add("latest " + tool)
	return m.latest[tool], nil
}

func (m *fakeMise) Install(ctx context.Context, tool, version string) error {
	m.ev.add("install " + tool + "@" + version)
	if m.hang {
		close(m.entered)
		<-ctx.Done()
		return ctx.Err()
	}
	return m.installErr[tool]
}

func (m *fakeMise) Where(_ context.Context, tool, version string) (string, error) {
	return "/mise/installs/" + tool + "/" + version, nil
}

// newStore is the real central table over a temp global.db.
func newStore(t *testing.T, clk clock.Clock) *toolver.Store {
	t.Helper()
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return toolver.NewStore(stores.Global, clk)
}

type fakeHook struct {
	ev   *events
	err  error
	peek func() string // the table's go value, read when the hook runs
	saw  string
}

func (h *fakeHook) Run(_ context.Context, argv []string) error {
	h.ev.add("hook " + strings.Join(argv, " "))
	if h.peek != nil {
		h.saw = h.peek()
	}
	return h.err
}

type rig struct {
	ev    *events
	clk   *clock.Fake
	mise  *fakeMise
	store *toolver.Store
	seed  map[string]string // table values the test put before the tick
	hook  *fakeHook
	notes []string
	cfg   Config
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ev := &events{}
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	r := &rig{
		ev:    ev,
		clk:   clk,
		mise:  &fakeMise{ev: ev, latest: map[string]string{}, installErr: map[string]error{}},
		store: newStore(t, clk),
		seed:  map[string]string{},
		hook:  &fakeHook{ev: ev},
	}
	r.hook.peek = func() string { return r.get("go") }
	r.cfg = Config{
		Clock:     r.clk,
		Mise:      r.mise,
		Table:     r.store,
		Hook:      r.hook,
		StatePath: filepath.Join(t.TempDir(), "toolmise.json"),
		Note: func(_ context.Context, text string) error {
			r.notes = append(r.notes, text)
			return nil
		},
	}
	return r
}

// put sets a table value before a tick; get reads it back.
func (r *rig) put(tool, version string) {
	if err := r.store.Set(tool, version); err != nil {
		panic(err)
	}
	r.seed[tool] = version
}

func (r *rig) get(tool string) string {
	v, err := r.store.Get(tool)
	if err != nil {
		panic(err)
	}
	return v
}

// tick runs one check with a fresh Watcher, as after a daemon restart.
func (r *rig) tick(t *testing.T) {
	t.Helper()
	if err := New(r.cfg).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) setAll(version string) {
	for _, tool := range toolver.Tools() {
		r.mise.latest[tool] = version
	}
}

// settle makes every tool current.
func (r *rig) settle() { r.settleBut() }

// settleBut makes every tool except the named ones current (locked at the
// latest release), so a test can look at those alone.
func (r *rig) settleBut(skip ...string) {
	for _, tool := range toolver.Tools() {
		if slices.Contains(skip, tool) {
			continue
		}
		r.mise.latest[tool] = "1.0.0"
		r.put(tool, "1.0.0")
	}
}

// changes is the install, hook and table events, without the lookups.
func (r *rig) changes() []string {
	var got []string
	for _, e := range r.ev.all() {
		if !strings.HasPrefix(e, "latest") {
			got = append(got, e)
		}
	}
	for _, tool := range toolver.Tools() { // the table writes, read back from the store
		if v := r.get(tool); v != r.seed[tool] {
			got = append(got, "set "+tool+"="+v)
		}
	}
	return got
}

// D-536: every tool of the fixed list is asked, with `mise latest <tool>`.
// test:toolmise-asks-latest-for-every-tool
func TestToolmiseAsksLatestForEveryTool(t *testing.T) {
	r := newRig(t)
	r.setAll("1.0.0")
	r.tick(t)
	var asked []string
	for _, e := range r.ev.all() {
		if tool, ok := strings.CutPrefix(e, "latest "); ok {
			asked = append(asked, tool)
		}
	}
	want := []string{"go", "node", "python", "pnpm", "rust", "uv", "bun", "golangci-lint", "gitleaks"}
	if !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked %v, want %v", asked, want)
	}
}

// D-536: only a plain stable version is accepted; anything else leaves the table,
// the available records and the installs alone.
// test:toolmise-rejects-unstable-output
func TestToolmiseRejectsUnstableOutput(t *testing.T) {
	for _, out := range []string{"", "1.28.0-rc1", "1.28rc1", "2.0.0-beta.1", "3.15.0a1", "v1.2.3", "latest", "1.2.3\n1.2.4", "1.2.3 extra", "1..2", "9999999999999999999999.1"} {
		r := newRig(t)
		r.mise.latest["go"] = out
		r.put("go", "1.27.5")
		r.tick(t)
		if got := r.changes(); len(got) != 0 {
			t.Errorf("output %q: events %v, want none", out, got)
		}
		if r.get("go") != "1.27.5" {
			t.Errorf("output %q changed the table to %q", out, r.get("go"))
		}
		if v, _ := r.available("go"); v != "" {
			t.Errorf("output %q recorded %q as available", out, v)
		}
	}
}

// D-536: a trailing newline (what mise prints) is fine; a lower or equal latest
// never installs or sets the table; the comparison is numeric.
// test:toolmise-never-goes-backwards
func TestToolmiseNeverGoesBackwards(t *testing.T) {
	r := newRig(t)
	r.mise.latest["go"] = "1.27.4\n"
	r.mise.latest["node"] = "26.15.1\n"
	r.mise.latest["pnpm"] = "9.9.9"
	r.put("go", "1.27.5")
	r.put("node", "26.15.1")
	r.put("pnpm", "12.30.1")
	r.tick(t)
	if got := r.changes(); len(got) != 0 {
		t.Errorf("events %v, want none", got)
	}
	r2 := newRig(t)
	r2.mise.latest["go"] = "1.100.0"
	r2.put("go", "1.27.5")
	r2.tick(t)
	if v, _ := r2.available("go"); v != "1.100.0" {
		t.Fatalf("available %q, want 1.100.0 (1.100 is newer than 1.27)", v)
	}
	if r2.get("go") != "1.27.5" {
		t.Fatalf("table %q, want unchanged", r2.get("go"))
	}
}

// D-536: with an empty table the current latest becomes the value once it is
// installed.
// test:toolmise-empty-table-takes-latest
func TestToolmiseEmptyTableTakesLatest(t *testing.T) {
	r := newRig(t)
	r.setAll("2.16.0")
	r.tick(t)
	for _, tool := range toolver.Tools() {
		if r.get(tool) != "2.16.0" {
			t.Errorf("%s = %q, want 2.16.0", tool, r.get(tool))
		}
	}
	if n := count(r.ev.all(), "install go@2.16.0"); n != 1 {
		t.Errorf("go installed %d times, want 1", n)
	}
}

// D-536: order is install, then the hook, then the table; the hook gets
// <argv...> <tool> <version> <install dir>.
// D-559: a tool with no locked version (a fresh machine) still gets the latest
// release installed, then locked, and nothing is recorded as available.
// test:toolmise-install-hook-table-order
func TestToolmiseInstallHookTableOrder(t *testing.T) {
	r := newRig(t)
	r.cfg.PostInstall = []string{"/opt/hooks/relink", "--fast"}
	r.settleBut("go")
	r.mise.latest["go"] = "1.27.6"
	r.tick(t)
	want := []string{
		"install go@1.27.6",
		"hook /opt/hooks/relink --fast go 1.27.6 /mise/installs/go/1.27.6",
		"set go=1.27.6",
	}
	if got := r.changes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if r.hook.saw != "" {
		t.Fatalf("the table held %q when the hook ran, want it still empty (set comes last)", r.hook.saw)
	}
	if v, _ := r.available("go"); v != "" {
		t.Fatalf("available go = %q right after locking it", v)
	}
}

// D-536: tools.post_install unset means no hook.
// test:toolmise-no-hook-when-unset
func TestToolmiseNoHookWhenUnset(t *testing.T) {
	r := newRig(t)
	r.settleBut("go")
	r.mise.latest["go"] = "1.27.6"
	r.tick(t)
	want := []string{"install go@1.27.6", "set go=1.27.6"}
	if got := r.changes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
}

// D-536: a failed install leaves that tool's table value, skips the hook, and
// the other tools carry on.
// test:toolmise-install-failure-keeps-table
func TestToolmiseInstallFailureKeepsTable(t *testing.T) {
	r := newRig(t)
	r.cfg.PostInstall = []string{"/opt/hooks/relink"}
	r.settleBut("go", "node")
	r.mise.latest["go"] = "1.27.6"
	r.mise.latest["node"] = "26.15.1"
	r.mise.installErr["go"] = errors.New("download failed")
	r.tick(t)
	if r.get("go") != "" {
		t.Errorf("go = %q, want it still unset", r.get("go"))
	}
	if r.get("node") != "26.15.1" {
		t.Errorf("node = %q, want 26.15.1 despite go failing", r.get("node"))
	}
	for _, e := range r.ev.all() {
		if strings.HasPrefix(e, "hook") && strings.Contains(e, " go ") {
			t.Errorf("hook ran for the failed install: %q", e)
		}
	}
}

// D-536: a failing hook is a failure of the upgrade: the table stays.
// test:toolmise-hook-failure-keeps-table
func TestToolmiseHookFailureKeepsTable(t *testing.T) {
	r := newRig(t)
	r.cfg.PostInstall = []string{"/opt/hooks/relink"}
	r.hook.err = errors.New("exit status 1")
	r.settleBut("go")
	r.mise.latest["go"] = "1.27.6"
	r.tick(t)
	if r.get("go") != "" {
		t.Fatalf("go = %q, want it still unset", r.get("go"))
	}
}

// D-536: an install that never ends is cut off by its timeout on the injected
// clock and counts as a failure.
// test:toolmise-install-timeout
func TestToolmiseInstallTimeout(t *testing.T) {
	r := newRig(t)
	r.mise.hang = true
	r.mise.entered = make(chan struct{})
	r.mise.latest["go"] = "1.27.6"
	r.settleBut("go")
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.tick(t)
	}()
	<-r.mise.entered
	r.clk.Advance(31 * time.Minute)
	<-done
	if r.get("go") != "" {
		t.Fatalf("go = %q, want it still unset after the timeout", r.get("go"))
	}
}

// D-536: a failure is retried at the next check and works then.
// test:toolmise-retries-at-next-check
func TestToolmiseRetriesAtNextCheck(t *testing.T) {
	r := newRig(t)
	r.settleBut("go")
	r.mise.latest["go"] = "1.27.6"
	r.mise.installErr["go"] = errors.New("network down")
	r.tick(t)
	delete(r.mise.installErr, "go")
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if r.get("go") != "1.27.6" {
		t.Fatalf("go = %q, want 1.27.6 after the retry", r.get("go"))
	}
}

// D-536: at most one check per 6 hours.
// test:toolmise-check-throttle
func TestToolmiseCheckThrottle(t *testing.T) {
	r := newRig(t)
	r.setAll("1.0.0")
	w := New(r.cfg)
	for _, d := range []time.Duration{0, time.Hour, 4 * time.Hour} {
		r.clk.Advance(d)
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(r.ev.all(), "latest go"); n != 1 {
		t.Fatalf("%d checks within 5h, want 1", n)
	}
	r.clk.Advance(2 * time.Hour)
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(r.ev.all(), "latest go"); n != 2 {
		t.Fatalf("%d checks after 7h, want 2", n)
	}
}

// D-536: the time of the last check survives a restart (a new Watcher on the
// same state file).
// test:toolmise-throttle-survives-restart
func TestToolmiseThrottleSurvivesRestart(t *testing.T) {
	r := newRig(t)
	r.setAll("1.0.0")
	r.tick(t)
	r.clk.Advance(time.Hour)
	r.tick(t)
	if n := count(r.ev.all(), "latest go"); n != 1 {
		t.Fatalf("%d checks, want 1 across the restart", n)
	}
	r.clk.Advance(5 * time.Hour)
	r.tick(t)
	if n := count(r.ev.all(), "latest go"); n != 2 {
		t.Fatalf("%d checks, want 2 after 6h", n)
	}
}

// D-536: a repeated failure leaves one note, not one per check, also across
// restarts; a recovery followed by a new failure is a new story.
// test:toolmise-repeated-failure-notes-once
func TestToolmiseRepeatedFailureNotesOnce(t *testing.T) {
	r := newRig(t)
	r.settleBut("go")
	r.mise.latest["go"] = "1.27.6"
	r.mise.installErr["go"] = errors.New("network down")
	var counts []int
	for range 5 {
		r.tick(t)
		counts = append(counts, len(r.notes))
		r.clk.Advance(6 * time.Hour)
	}
	if !reflect.DeepEqual(counts, []int{0, 1, 1, 1, 1}) {
		t.Fatalf("notes after each check %v, want [0 1 1 1 1]", counts)
	}
	if !strings.Contains(r.notes[0], "go") || !strings.Contains(r.notes[0], "1.27.6") {
		t.Errorf("note %q names neither the tool nor the version", r.notes[0])
	}
	delete(r.mise.installErr, "go")
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.mise.latest["node"] = "not a version" // a new story: node's lookup fails
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if len(r.notes) != 2 {
		t.Fatalf("%d notes after a second failure story, want 2", len(r.notes))
	}
}

func count(evs []string, want string) int {
	n := 0
	for _, e := range evs {
		if e == want {
			n++
		}
	}
	return n
}

// D-536: a mise that is broken for every tool is one note, not nine.
// test:toolmise-broken-mise-one-note
func TestToolmiseBrokenMiseOneNote(t *testing.T) {
	r := newRig(t)
	r.settle()
	for _, tool := range toolver.Tools() {
		r.mise.latest[tool] = "" // nothing usable on stdout
	}
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if len(r.notes) != 1 {
		t.Fatalf("%d notes, want 1", len(r.notes))
	}
	for _, tool := range toolver.Tools() {
		if !strings.Contains(r.notes[0], tool+" ") {
			t.Errorf("note lacks %s: %q", tool, r.notes[0])
		}
	}
}
