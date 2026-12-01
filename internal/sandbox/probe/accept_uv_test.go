package probe

import (
	"os"
	"strings"
	"testing"
)

// TestAcceptUvCheckoutOutlivesRunDir drives a session checkout through two Runs
// with separate run directories, as a requirement's retries do: the uv cache of
// Run 1 is deleted with its run dir, and the .venv stays in the checkout. Gated
// like TestAcceptRealWarmCache; FOREMAN_TEST_ACCEPT_ONLY selects the scenario
// (heal, runonly, work, valuation).
func TestAcceptUvCheckoutOutlivesRunDir(t *testing.T) {
	h := newAcceptHarness(t)
	only := os.Getenv("FOREMAN_TEST_ACCEPT_UV")
	if only == "" {
		t.Skip("FOREMAN_TEST_ACCEPT_UV not set")
	}
	step := func(r acceptRun, dir, name string, argv ...string) int {
		code, out := h.exec(r, dir, argv...)
		t.Logf("%s: exit %d, run dir %d files\n%s", name, code, countFiles(r.tmp), out)
		return code
	}
	two := func(r acceptRun) acceptRun { // a new run directory over the same checkout
		if err := os.RemoveAll(r.tmp); err != nil {
			t.Fatal(err)
		}
		r.tmp += "2"
		mustMkdir(t, r.tmp)
		return r
	}
	imports := []string{"python", "-c", "import numpy, pandas, grpc, lxml.etree; print(numpy.zeros(2).sum(), pandas.Series([1]).sum())"}
	sync := []string{"uv", "sync", "--offline", "--frozen"}
	switch only {
	case "heal":
		r := h.newRun("heal")
		step(r, "pyside", "run1 sync", sync...)
		r = two(r)
		step(r, "pyside", "run2 sync", sync...)
		step(r, "pyside", "run2 import", append([]string{"uv", "run", "--offline", "--frozen"}, imports...)...)
	case "runonly":
		r := h.newRun("runonly")
		step(r, "pyside", "run1 sync", sync...)
		r = two(r)
		step(r, "pyside", "run2 uv run only", append([]string{"uv", "run", "--offline", "--frozen"}, imports...)...)
	case "work":
		r := h.newRun("work")
		step(r, "pyside", "sync", sync...)
		step(r, "pyside", "ruff", "uv", "run", "--offline", "--frozen", "ruff", "check", ".")
		step(r, "pyside", "mypy", "uv", "run", "--offline", "--frozen", "mypy", "--strict", "src", "tests")
		step(r, "pyside", "pytest", "uv", "run", "--offline", "--frozen", "pytest", "-n", "auto")
	case "valuation":
		r := h.newRun("valuation")
		step(r, "tools/compute-golden/valuation", "sync", sync...)
		code := step(r, "tools/compute-golden/valuation", "duckdb", "uv", "run", "--offline", "--frozen", "python", "-c", "import duckdb; print(duckdb.__version__)")
		if code != 0 {
			t.Error(strings.Repeat("-", 3), "duckdb import failed")
		}
	}
}
