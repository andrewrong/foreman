package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:health-due-when-sandbox-runtime-changes (D-314): a verdict is not trusted
// once the sandbox runtime L0 runs in changed (node_dir, srt paths, base PATH)
// at the same head and version; an unchanged runtime keeps it.
func TestHealthDueWhenSandboxRuntimeChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stores, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	base := Config{Project: "a", L0: [][]string{{"go", "test", "./..."}}, NodeDir: "/n/24.22.1", SrtPath: "/srt", SrtSysvPath: "/srt-sysv", Path: "/usr/bin:/bin"}
	newHealth := func(cfg Config) *failure.Health {
		h := &failure.Health{DB: stores.Global, Clock: clk, Project: "a", Enabled: true,
			Head:   func(context.Context) (string, bool, error) { return "h1", true, nil },
			Config: healthConfigFor(cfg, cfg.projectConfigs()[0]),
			Run: func(context.Context, string) (stagecheck.Health, error) {
				return stagecheck.Health{Detail: "node ENOENT"}, nil
			}}
		if err := h.Load(ctx); err != nil {
			t.Fatal(err)
		}
		return h
	}
	// D-532: the identity differs from the one recorded under the node_dir-first PATH order.
	legacy := failure.HealthConfig(base.L0, false, false, nil, nil, "node=/n/24.22.1\x00srt=/srt\x00path=/usr/bin:/bin\x00r1=")
	if healthConfigFor(base, base.projectConfigs()[0]) == legacy {
		t.Error("identity equals the node_dir-first one: old verdicts would be reused")
	}
	running := newHealth(base) // a fresh one is due at once (D-384)
	if _, err := running.Check(ctx, "h1"); err != nil {
		t.Fatal(err)
	}
	dueWith := func(cfg Config) (due bool) {
		running.Config = healthConfigFor(cfg, cfg.projectConfigs()[0])
		_, due, _ = running.Due(ctx)
		return
	}
	if dueWith(base) {
		t.Fatal("same head and same runtime: want no recheck")
	}
	for name, mut := range map[string]func(*Config){
		"node_dir": func(c *Config) { c.NodeDir = "/n/24.22.2" },
		"srt_path": func(c *Config) { c.SrtPath = "/srt2" },
		"path":     func(c *Config) { c.Path = "/opt/bin:/usr/bin:/bin" },
	} {
		c := base
		if mut(&c); !dueWith(c) {
			t.Errorf("%s changed, same head: want a recheck", name)
		}
	}
	// srt_sysv_path matters only to a project that opted into SysV IPC.
	c := base
	if c.SrtSysvPath = "/srt-sysv2"; dueWith(c) {
		t.Error("srt_sysv_path changed for a project without sysv_ipc: want no recheck")
	}
	on, onChanged := base, base
	on.SysvIPC, onChanged.SysvIPC, onChanged.SrtSysvPath = true, true, "/srt-sysv2"
	if healthConfigFor(on, on.projectConfigs()[0]) == healthConfigFor(onChanged, onChanged.projectConfigs()[0]) {
		t.Error("srt_sysv_path changed for a sysv_ipc project: want a new identity")
	}
}
