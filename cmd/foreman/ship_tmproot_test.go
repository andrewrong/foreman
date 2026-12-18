package main

import (
	"io"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// test:ship-gate-tmp-root-from-runtime (D-499): `foreman ship` builds its gate
// from runtime.toml, so tmp_root reaches the gate's scratch dirs; unset keeps
// the system temp dir.
func TestShipGateTmpRootFromRuntime(t *testing.T) {
	got := gateConfig(t.TempDir(), t.TempDir(), schema.Runtime{TmpRoot: "/ram"}, io.Discard).TmpRoot
	if got != "/ram" {
		t.Errorf("gate TmpRoot = %q, want the runtime.toml tmp_root", got)
	}
	if got := gateConfig(t.TempDir(), t.TempDir(), schema.Runtime{}, io.Discard).TmpRoot; got != "" {
		t.Errorf("gate TmpRoot = %q, want empty when tmp_root is unset", got)
	}
}
