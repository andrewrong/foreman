package deploytest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:parked-switch-extends-round-deadline (D-628): the switch a drain
// parked runs inside a later round, which may take as long as a deploy.
func TestParkedSwitchExtendsRoundDeadline(t *testing.T) {
	t.Parallel()
	r := New(t)
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(deploy.DrainState{Draining: true, Ready: ready.Load()})
	}))
	t.Cleanup(srv.Close)
	during := r.File("round-during-migrate.json")
	s := r.Service("app", func(s *services.Service) {
		s.Lifecycle = srv.URL
		s.Migrate = []string{"sh", "-c", "cp " + filepath.Join(r.Home, "run", "keeper-round.json") + " " + during + " || true"}
	})
	ready.Store(true)
	r.Commit("ok")
	if res := r.Deploy(s); res.Result != deploy.ResultOK {
		t.Fatalf("first: %+v", res)
	}
	ready.Store(false)
	if err := os.MkdirAll(filepath.Join(r.Remote, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Put("migrations/1.sql", "select 1")
	r.Commit("ok")
	if res := r.Deploy(s); res.Result != deploy.ResultDraining {
		t.Fatalf("second did not park: %+v", res)
	}
	ready.Store(true)
	_ = os.Remove(during)
	if rs := r.Dep.Advance(context.Background()); len(rs) != 1 || rs[0].Result != deploy.ResultOK {
		t.Fatalf("advance: %+v", rs)
	}
	var round struct{ Due time.Time }
	raw, err := os.ReadFile(during)
	if err != nil || json.Unmarshal(raw, &round) != nil {
		t.Fatalf("no round deadline during the parked switch: %v %s", err, raw)
	}
	if left := round.Due.Sub(r.Dep.Clock.Now()); left < 30*time.Minute {
		t.Errorf("deadline only %s ahead", left)
	}
}
