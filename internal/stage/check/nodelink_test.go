package check

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// warmPnpm installs like pnpm in a root workspace with member web.
const warmPnpm = `#!/bin/sh
echo x > "$PNPM_STORE/pkg"
root=$(dirname "$PWD")
mkdir -p "$root/node_modules/.pnpm/dep@1/node_modules/dep" "$PWD/node_modules"
echo 'module.exports = 42' > "$root/node_modules/.pnpm/dep@1/node_modules/dep/index.js"
ln -s .pnpm/dep@1/node_modules/dep "$root/node_modules/dep"
ln -s ../../node_modules/.pnpm/dep@1/node_modules/dep "$PWD/node_modules/dep"
`

func nodeSeed() map[string]string {
	return map[string]string{
		"pnpm-lock.yaml":      "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n  web:\n    dependencies: {}\n",
		"pnpm-workspace.yaml": "packages:\n  - web\n",
		"package.json":        `{"name":"root"}`,
		"web/package.json":    `{"name":"web"}`,
		"web/tsconfig.json":   "{}\n",
		"web/src/a.ts":        "export const a = 1\n",
	}
}

func putFile(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// warmNode warms a cache master for the workspace of nodeSeed with a fake pnpm
// and returns the master and the directory of the fake pnpm of the prepare step.
func warmNode(t *testing.T, w *world) (master, pre string) {
	t.Helper()
	bin := filepath.Join(w.root, "bin")
	pre = filepath.Join(bin, "pnpm")
	putFile(t, pre, "#!/bin/sh\necho prepare-ran\n", 0o700)
	putFile(t, filepath.Join(bin, "warm", "pnpm"), warmPnpm, 0o700)
	src, master := filepath.Join(w.root, "warmsrc"), filepath.Join(w.root, "cache")
	for n, c := range nodeSeed() {
		if n != "web/src/a.ts" {
			putFile(t, filepath.Join(src, n), c, 0o600)
		}
	}
	putFile(t, filepath.Join(src, "go.sum"), "", 0o600)
	if err := os.MkdirAll(master, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, "warm") + ":/usr/bin:/bin"
	res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: path,
		Sandbox: &launch.LangSandbox{Launcher: launch.Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(w.root, "db")},
			SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}},
		Langs: []launch.LangWarm{{Lang: "typescript", Dir: "web", Caches: map[string]string{"PNPM_STORE": "pnpm-store"},
			Commands: [][]string{{"pnpm", "install"}}}}})
	if err != nil || len(res.LangFailed) != 0 {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	return master, pre
}

// checkNodeLog runs the check stage over the change with a prepare install and
// one L0 command, and returns the L0 log.
func checkNodeLog(t *testing.T, w *world, pre string, change map[string]string) string {
	t.Helper()
	w.writeFiles(change)
	prof := model.Profile{Lang: "typescript", Markers: []string{"package.json"}, RequireAlso: []string{"tsconfig.json"}, Exts: []string{".ts"},
		Prepare: [][]string{{pre, "install", "--frozen-lockfile"}},
		L0:      [][]string{{"sh", "-c", "echo l0-ran"}}}
	r := w.req()
	r.Commands, r.Profiles = nil, []model.Profile{prof}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v", ev, err)
	}
	b, err := os.ReadFile(filepath.Join(r.RunDir, L0LogFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:check-skips-prepare-at-a-linked-root (D-180): the check stage of a
// checkout whose dependency inputs match the warm cache runs no prepare install
// (the warm node_modules is linked in) and still runs the L0 command after it;
// a checkout whose lock differs installs as before.
func TestCheckSkipsPrepareAtALinkedRoot(t *testing.T) {
	t.Parallel()
	t.Run("inputs match", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, nodeSeed())
		master, pre := warmNode(t, w)
		w.env.Policy.ProjectCacheDir = master
		log := checkNodeLog(t, w, pre, map[string]string{"web/src/a.ts": "export const a = 2\n"})
		mustHave(t, log, "l0-ran")
		mustNot(t, log, "prepare-ran")
	})
	t.Run("lock differs", func(t *testing.T) {
		t.Parallel()
		w := newWorldSeeded(t, nil, nodeSeed())
		master, pre := warmNode(t, w)
		w.env.Policy.ProjectCacheDir = master
		log := checkNodeLog(t, w, pre, map[string]string{"web/src/a.ts": "export const a = 2\n",
			"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n"})
		mustHave(t, log, "l0-ran", "prepare-ran")
	})
}
