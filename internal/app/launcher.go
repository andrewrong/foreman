package app

import (
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// newLauncher is the launcher of every sandbox of the pipeline: sessions, L0,
// acceptance, replay and prepare steps. It keeps them off live ports (D-650).
func newLauncher(cfg Config) (launch.Launcher, error) {
	return (launch.Launcher{SrtPath: cfg.SrtPath, SrtSysvPath: cfg.SrtSysvPath, NodeDir: cfg.NodeDir, PassThrough: cfg.SrtPath == "",
		KnownPorts: func() ([]int, error) { return services.LoopbackPorts(cfg.Home, cfg.LoopbackAddrs) }}).Resolve()
}
