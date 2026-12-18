package probe

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

type acceptRun struct{ checkout, tmp string }

// acceptHarness runs real commands through the real Launcher in srt against a
// copy of a project cache (FOREMAN_TEST_ACCEPT_MASTER) with checkouts cloned from
// a project mirror (FOREMAN_TEST_ACCEPT_MIRROR, read only).
type acceptHarness struct {
	t      *testing.T
	master string
	root   string
	newRun func(name string) acceptRun
	// newRunIn is a Run whose checkout lies inside its run dir (RunTmp/l0), as
	// for L0, check, health and baseline.
	newRunIn func(name string) acceptRun
	exec     func(r acceptRun, dir string, argv ...string) (int, string)
}

func newAcceptHarness(t *testing.T) *acceptHarness {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	master := envOrSkip(t, "FOREMAN_TEST_ACCEPT_MASTER")
	mirror := envOrSkip(t, "FOREMAN_TEST_ACCEPT_MIRROR")
	tools := strings.Split(envOrSkip(t, "FOREMAN_TEST_ACCEPT_PATH"), ":")
	lau, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	d, err := os.MkdirTemp(testkit.ShortRoot(), "fmx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	root, _ := filepath.EvalSymlinks(d)
	path := strings.Join(append(append([]string{}, tools...), "/opt/homebrew/bin", "/usr/bin", "/bin"), ":")
	owner, _ := os.UserHomeDir()
	h := &acceptHarness{t: t, master: master, root: root}
	h.newRun = func(name string) acceptRun {
		r := acceptRun{checkout: filepath.Join(root, name, "repo"), tmp: filepath.Join(root, name, "run")}
		mustMkdir(t, r.tmp, filepath.Dir(r.checkout))
		hostGit(t, root, "clone", "-q", "--shared", "--", mirror, r.checkout)
		return r
	}
	h.newRunIn = func(name string) acceptRun {
		r := acceptRun{tmp: filepath.Join(root, name, "run")}
		r.checkout = filepath.Join(r.tmp, "l0")
		mustMkdir(t, r.tmp)
		hostGit(t, root, "clone", "-q", "--shared", "--", mirror, r.checkout)
		return r
	}
	h.exec = func(r acceptRun, dir string, argv ...string) (int, string) {
		in := policy.Inputs{
			SessionRepo: r.checkout, RunTmp: r.tmp, MirrorRepo: mirror, OwnerHome: owner,
			ReadPaths: []string{os.Getenv("FOREMAN_TEST_ACCEPT_READ"), "/opt/homebrew"},
			DenyWrite: []string{master, mirror}, ProjectCacheDir: master, Path: path,
			GoFlags: policy.DefaultGoFlags, Families: policy.AllFamilies(),
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"},
			LangCaches: map[string]string{"npm_config_cache": "npm", "npm_config_store_dir": "pnpm-store", "UV_CACHE_DIR": "uv", "UV_PYTHON_INSTALL_DIR": "uv-python"},
		}
		pol, err := policy.New(in)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute) // hang-guard
		defer cancel()
		var out bytes.Buffer
		ex, err := lau.Run(ctx, pol, argv, launch.IO{Stdout: &out, Stderr: &out, Dir: dir, ExtraEnv: extraEnv()})
		if err != nil {
			t.Fatalf("launch %v: %v", argv, err)
		}
		s := out.String()
		if len(s) > 3000 {
			s = s[len(s)-3000:]
		}
		return ex.Code, s
	}
	h.recordDeps()
	return h
}

// recordDeps writes the dependency-input record of the copied cache with the
// production function, from a checkout of the mirror, as the warm-up does.
func (h *acceptHarness) recordDeps() {
	t := h.t
	ver, err := filepath.EvalSymlinks(filepath.Join(h.master, "warm"))
	if err != nil {
		t.Fatalf("acceptance master has no warm version: %v", err)
	}
	src := filepath.Join(h.root, "record-src")
	hostGit(t, h.root, "clone", "-q", "--shared", "--", os.Getenv("FOREMAN_TEST_ACCEPT_MIRROR"), src)
	pnpm := map[string]string{"npm_config_cache": "npm", "npm_config_store_dir": "pnpm-store"}
	uv := map[string]string{"UV_CACHE_DIR": "uv", "UV_PYTHON_INSTALL_DIR": "uv-python"}
	langs := []launch.LangWarm{
		{Lang: "pnpm", Dir: "web", Caches: pnpm},
		{Lang: "uv", Dir: "pyside", Caches: uv},
		{Lang: "uv", Dir: "tools/compute-golden/valuation", Caches: uv},
	}
	if err := launch.WriteDepInputs(ver, src, langs, nil); err != nil {
		t.Fatal(err)
	}
}

// private reports whether the Run dir holds its own copy of cache name.
func (r acceptRun) private(name string) bool {
	_, err := os.Lstat(filepath.Join(r.tmp, name))
	return err == nil
}
