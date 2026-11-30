package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

func newKeeper(r *rig, ss ...*services.Service) (*Keeper, *[]ask.Ask) {
	m := map[string]*services.Service{}
	for _, s := range ss {
		m[s.Name] = s
	}
	var asked []ask.Ask
	return &Keeper{Home: r.home, Clock: r.clk, Dep: r.dep, Sup: r.sup,
		Services: func() (map[string]*services.Service, error) { return m, nil },
		Ask:      func(_ context.Context, a ask.Ask) error { asked = append(asked, a); return nil },
		Notify:   r.dep.Notify}, &asked
}

func TestKeeperHoldPathAsksOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) {
		s.DeployPaths = []string{"**/*.go"}
		s.DeployHoldPaths = []string{"db/migrations/"}
	})
	k, asked := newKeeper(r, s)
	ctx := context.Background()
	r.commit("ok")

	if err := Enqueue(r.home, Request{ID: "r1", Repo: "acme/app", Files: []string{"main.go", "db/migrations/001.sql"}}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if r.builds() != 0 || CurrentSHA(s) != "" {
		t.Fatal("a merge touching a hold path was deployed")
	}
	if len(*asked) != 1 {
		t.Fatalf("asks = %d, want 1", len(*asked))
	}
	a := (*asked)[0]
	if err := a.Validate(); err != nil {
		t.Fatalf("ask is not valid: %v", err)
	}
	if a.Category != "B" || a.Recommended != "wait" || !strings.Contains(a.Situation, "db/migrations/001.sql") {
		t.Fatalf("ask: %+v", a)
	}
	if left, _ := os.ReadDir(inbox(r.home)); len(left) != 0 {
		t.Fatalf("request left in the inbox: %v", left)
	}

	// Without the hold path the same service deploys by itself.
	_ = Enqueue(r.home, Request{ID: "r2", Repo: "acme/app", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if CurrentSHA(s) == "" || len(*asked) != 1 {
		t.Fatalf("clean merge not deployed (current %q) or asked again", CurrentSHA(s))
	}

	// A change outside deploy_paths, or another repository, deploys nothing.
	before := r.builds()
	_ = Enqueue(r.home, Request{ID: "r3", Repo: "acme/app", Files: []string{"README.md"}})
	_ = Enqueue(r.home, Request{ID: "r4", Repo: "acme/other", Files: []string{"main.go"}})
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if r.builds() != before {
		t.Fatal("deployed for an unaffected change")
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

func TestKeeperReexecsWhenBinaryChanges(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	bin := filepath.Join(t.TempDir(), "foreman")
	if err := os.WriteFile(bin, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	k, _ := newKeeper(r)
	var execed []string
	k.SelfBin, k.Reexec = bin, func(p string) error { execed = append(execed, p); return nil }
	k.selfID = fileID(bin)
	if err := k.Poll(context.Background()); err != nil || len(execed) != 0 {
		t.Fatalf("re-executed an unchanged binary: %v %v", execed, err)
	}
	if err := os.WriteFile(bin, []byte("version two"), 0o755); err != nil {
		t.Fatal(err)
	}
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
