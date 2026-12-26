package configedit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

type approves struct{}

func (approves) Ask(context.Context, ask.Ask) error             { return nil }
func (approves) Answer(context.Context, string) (string, error) { return "apply", nil }

type pulling struct {
	roundFile string
	seen      []byte
}

func (p *pulling) PendingImages(context.Context, *services.Service) []string { return nil }

func (p *pulling) UpgradeImages(context.Context, *services.Service, []string) error {
	p.seen, _ = os.ReadFile(p.roundFile)
	return nil
}

// test:image-upgrade-extends-round-deadline (D-628): an approved image upgrade
// pulls inside the round, which may take as long as a deploy.
func TestImageUpgradeExtendsRoundDeadline(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := &services.Service{Name: "db", Way: "docker", Dir: filepath.Join(home, "services", "db")}
	file := filepath.Join(s.Dir, "run", "upgrade.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"identity":"img","items":["img"],"ask_id":"a","sent":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	img := &pulling{roundFile: filepath.Join(home, "run", "keeper-round.json")}
	clk := clock.NewFake(time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC))
	u := &Upgrades{Home: home, Clock: clk, Owner: approves{}, Images: img, Notify: func(string) {}}
	u.Poll(context.Background(), []*services.Service{s})
	var round struct{ Due time.Time }
	if json.Unmarshal(img.seen, &round) != nil || round.Due.Sub(clk.Now()) < 30*time.Minute {
		t.Errorf("no long round deadline during the upgrade: %q", img.seen)
	}
}
