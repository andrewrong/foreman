package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/ownerask"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeOwner stands in for foremand on the other side of the socket: it keeps
// the notices and asks it was given and the answers the owner "tapped".
type fakeOwner struct {
	mu      sync.Mutex
	down    bool
	notices []string
	asks    []ask.Ask
	answers map[string]string
	ci      string                                      // CI state answered for every commit
	ciAsked []string                                    // the workflows asked about, comma-joined, per call
	ciBy    func(sha string, workflows []string) string // when set, answers per commit and workflow
}

func (o *fakeOwner) check() error {
	if o.down {
		return errors.New("foremand is not running")
	}
	return nil
}

func (o *fakeOwner) Notice(_ context.Context, t string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.check(); err != nil {
		return err
	}
	o.notices = append(o.notices, t)
	return nil
}

func (o *fakeOwner) Ask(_ context.Context, a ask.Ask) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.check(); err != nil {
		return err
	}
	for _, x := range o.asks {
		if x.ID == a.ID {
			return nil
		}
	}
	o.asks = append(o.asks, a)
	return nil
}

func (o *fakeOwner) Answer(_ context.Context, id string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.answers[id], o.check()
}

func (o *fakeOwner) CI(_ context.Context, _, sha string, workflows []string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ciAsked = append(o.ciAsked, strings.Join(workflows, ","))
	if o.ciBy != nil {
		return o.ciBy(sha, workflows), o.check()
	}
	return o.ci, o.check()
}

func (o *fakeOwner) set(f func()) { o.mu.Lock(); defer o.mu.Unlock(); f() }

func (o *fakeOwner) asked() []ask.Ask {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]ask.Ask(nil), o.asks...)
}

func newKeeper(r *rig, ss ...*services.Service) (*Keeper, *fakeOwner) {
	m := map[string]*services.Service{}
	for _, s := range ss {
		m[s.Name] = s
	}
	o := &fakeOwner{answers: map[string]string{}, ci: "green"}
	out := &ownerask.Outbox{Home: r.home, Clock: r.clk, Owner: o}
	r.dep.Notify = out.Send
	r.dep.Gate = r.dep.OwnerGate(o)
	return &Keeper{Home: r.home, Clock: r.clk, Dep: r.dep, Sup: r.sup, Owner: o, Out: out,
		Services: func() (map[string]*services.Service, error) { return m, nil },
		Notify:   out.Send}, o
}

func TestKeeperHoldPathAsksOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.DeployPaths = []string{"**/*.go"}
		s.DeployHoldPaths = []string{"db/migrations/"}
	})
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	r.commit("ok")
	poll := func() {
		t.Helper()
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// foremand is down when the merge is seen: the question waits, nothing deploys.
	owner.set(func() { owner.down = true })
	if err := Enqueue(r.home, Request{ID: "r1", Repo: "acme/app", Files: []string{"main.go", "db/migrations/001.sql"}}); err != nil {
		t.Fatal(err)
	}
	poll()
	if len(owner.asked()) != 0 || r.builds() != 0 {
		t.Fatal("asked through a dead foremand, or deployed a hold-path merge")
	}
	owner.set(func() { owner.down = false })
	poll()
	asks := owner.asked()
	if len(asks) != 1 {
		t.Fatalf("asks = %d, want 1 once foremand is back", len(asks))
	}
	a := asks[0]
	if err := a.Validate(); err != nil {
		t.Fatalf("ask is not valid: %v", err)
	}
	if a.Category != "B" || a.Recommended != "wait" || !strings.Contains(a.Situation, "db/migrations/001.sql") {
		t.Fatalf("ask: %+v", a)
	}
	poll()
	if r.builds() != 0 || len(owner.asked()) != 1 {
		t.Fatal("deployed before the owner answered, or asked twice")
	}

	// "wait" leaves the service alone.
	owner.set(func() { owner.answers[a.ID] = "wait" })
	poll()
	if r.builds() != 0 || CurrentSHA(s) != "" {
		t.Fatal("deployed after the owner said wait")
	}
	if left, _ := os.ReadDir(k.holdsDir()); len(left) != 0 {
		t.Fatalf("answered hold left behind: %v", left)
	}

	// "deploy" proceeds.
	_ = Enqueue(r.home, Request{ID: "r2", Repo: "acme/app", Files: []string{"db/migrations/002.sql"}})
	poll()
	second := owner.asked()[1]
	owner.set(func() { owner.answers[second.ID] = "deploy" })
	poll()
	if CurrentSHA(s) == "" {
		t.Fatal("not deployed after the owner said deploy")
	}

	// Without the hold path the same service deploys by itself; unaffected
	// changes and other repositories deploy nothing.
	next := r.commit("ok", "main.go") // the commit really changes a deployable file
	_ = Enqueue(r.home, Request{ID: "r3", Repo: "acme/app", Files: []string{"main.go"}})
	poll()
	if len(owner.asked()) != 2 || CurrentSHA(s) != next {
		t.Fatalf("clean merge not deployed (current %q)", CurrentSHA(s))
	}
	before := r.builds()
	_ = Enqueue(r.home, Request{ID: "r4", Repo: "acme/app", Files: []string{"README.md"}})
	_ = Enqueue(r.home, Request{ID: "r5", Repo: "acme/other", Files: []string{"main.go"}})
	poll()
	if r.builds() != before {
		t.Fatal("deployed for an unaffected change")
	}
}

func TestKeeperPendingMigrationAsksOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.MigrateCheck = []string{"sh", "-c", "exit 1"} })
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	sha := r.commit("ok")
	_ = Enqueue(r.home, Request{ID: "r1", Repo: "acme/app", Files: []string{"main.go"}})
	for range 2 {
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	asks := owner.asked()
	if len(asks) != 1 || asks[0].Category != "B" || !strings.Contains(asks[0].Situation, "migrate_check") {
		t.Fatalf("asks: %+v", asks)
	}
	if CurrentSHA(s) != "" {
		t.Fatal("switched over a pending migration")
	}
	// The owner says "recheck" before running the migration: the check still fails, nothing switches.
	owner.set(func() { owner.answers[asks[0].ID] = "recheck" })
	r.clk.Advance(time.Minute) // the owner taps later than the question was asked
	for range 2 {
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if CurrentSHA(s) != "" || len(owner.asked()) != 2 {
		t.Fatalf("current %q, asks %d: an answer must not replace the check (D-227)", CurrentSHA(s), len(owner.asked()))
	}
	// The migration ran (the check passes now) and the owner rechecks.
	s.MigrateCheck = []string{"true"}
	owner.set(func() { owner.answers[owner.asks[1].ID] = "recheck" })
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != sha {
		t.Fatalf("current %q, want %s", CurrentSHA(s), sha)
	}
	// A passing check deploys without asking.
	s.MigrateCheck = []string{"true"}
	next := r.commit("ok", "n1")
	_ = Enqueue(r.home, Request{ID: "r2", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != next || len(owner.asked()) != 2 {
		t.Fatalf("current %q, asks %d", CurrentSHA(s), len(owner.asked()))
	}
}

func TestKeeperNoticesWaitForForeman(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	owner := &fakeOwner{answers: map[string]string{}}
	var out strings.Builder
	box := &ownerask.Outbox{Home: r.home, Out: &out, Clock: r.clk, Owner: owner}
	owner.down = true
	box.Send("notice alpha")
	r.clk.Advance(time.Second)
	box.Send("notice beta")
	box.Flush(context.Background())
	if len(owner.notices) != 0 {
		t.Fatal("delivered through a dead foremand")
	}
	owner.set(func() { owner.down = false })
	box.Flush(context.Background())
	if len(owner.notices) != 2 || owner.notices[0] != "notice alpha" || owner.notices[1] != "notice beta" {
		t.Fatalf("delivered %v, want both in order", owner.notices)
	}
	box.Flush(context.Background())
	if len(owner.notices) != 2 {
		t.Fatal("delivered twice")
	}
	log, _ := os.ReadFile(filepath.Join(r.home, "keeper", "notices.log"))
	if strings.Count(string(log), "\n") != 2 || strings.Count(out.String(), "\n") != 2 {
		t.Fatalf("log %q, out %q", log, out.String())
	}
	box.Send("live")
	if len(owner.notices) != 3 {
		t.Fatal("a reachable foremand gets the notice at once")
	}
}

func TestKeeperManualDeployFromInbox(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.Deploy = "owner" })
	k, _ := newKeeper(r, s)
	sha := r.commit("ok")
	if err := Enqueue(r.home, Request{Service: "svc", Manual: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) != sha {
		t.Fatalf("current %q, want %s", CurrentSHA(s), sha)
	}
}

// fakeSelf gives k a stand-in binary (a later change makes Poll re-execute it; paths go to execed).
func fakeSelf(t *testing.T, k *Keeper, execed *[]string) string {
	bin := filepath.Join(t.TempDir(), "foreman")
	testkit.WriteFileMode(t, bin, "v1", 0o755)
	k.SelfBin, k.Reexec, k.selfID = bin, func(p string) error { *execed = append(*execed, p); return nil }, fileID(bin)
	return bin
}

func TestKeeperReexecsWhenBinaryChanges(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	k, _ := newKeeper(r)
	var execed []string
	bin := fakeSelf(t, k, &execed)
	if err := k.Poll(context.Background()); err != nil || len(execed) != 0 {
		t.Fatalf("re-executed an unchanged binary: %v %v", execed, err)
	}
	testkit.WriteFileMode(t, bin, "version two", 0o755)
	if err := k.Poll(context.Background()); err != nil || len(execed) != 1 || execed[0] != bin {
		t.Fatalf("not re-executed after the binary changed: %v %v", execed, err)
	}
}

func TestKeeperRunStopsWithContext(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	k, _ := newKeeper(r)
	k.Tick = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
}
