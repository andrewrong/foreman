package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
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

// warmLangs warms a new cache master from the seed minus its .ts files and returns it.
func warmLangs(t *testing.T, w *world, seed map[string]string, path string, langs ...launch.LangWarm) string {
	t.Helper()
	src, master := filepath.Join(w.root, "warmsrc"), filepath.Join(w.root, "cache")
	for n, c := range seed {
		if !strings.HasSuffix(n, ".ts") {
			testkit.WriteFileMode(t, filepath.Join(src, n), c, 0o600)
		}
	}
	testkit.WriteFileMode(t, filepath.Join(src, "go.sum"), "", 0o600)
	testkit.Mkdir(t, master)
	res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: path,
		Sandbox: &launch.LangSandbox{Launcher: launch.Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(w.root, "db")},
			SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}},
		Langs: langs})
	if err != nil || len(res.LangFailed) != 0 {
		t.Fatalf("warm-up: %+v %v", res, err)
	}
	return master
}

// warmNode warms a cache master for the workspace of nodeSeed with a fake pnpm
// and returns the master and the directory of the fake pnpm of the prepare step.
func warmNode(t *testing.T, w *world) (master, pre string) {
	t.Helper()
	bin := filepath.Join(w.root, "bin")
	pre = filepath.Join(bin, "pnpm")
	testkit.WriteFileMode(t, pre, "#!/bin/sh\necho prepare-ran\n", 0o700)
	testkit.WriteFileMode(t, filepath.Join(bin, "warm", "pnpm"), warmPnpm, 0o700)
	path := filepath.Join(bin, "warm") + ":/usr/bin:/bin"
	master = warmLangs(t, w, nodeSeed(), path, launch.LangWarm{Lang: "typescript", Dir: "web", Caches: map[string]string{"PNPM_STORE": "pnpm-store"},
		Commands: [][]string{{"pnpm", "install"}}})
	return master, pre
}

// checkNodeLog runs the check stage over the change with a prepare install and
// one L0 shell command, and returns the L0 log.
func checkNodeLog(t *testing.T, w *world, prepare []string, l0 string, change map[string]string) string {
	t.Helper()
	w.writeFiles(change)
	prof := model.Profile{Lang: "typescript", Markers: []string{"package.json"}, RequireAlso: []string{"tsconfig.json"}, Exts: []string{".ts"},
		Prepare: [][]string{prepare},
		L0:      [][]string{{"sh", "-c", l0}}}
	r := w.req()
	r.Commands, r.Profiles = nil, []model.Profile{prof}
	ev, err := Run(context.Background(), w.env, r)
	mustPass(t, ev, err)
	return readLog(t, r)
}

// test:check-skips-prepare-at-a-linked-root (D-180): the check stage of a
// checkout whose dependency inputs match the warm cache runs no prepare install
// (the warm node_modules is linked in) and still runs the L0 command after it;
// a checkout whose lock differs installs as before.
func TestCheckSkipsPrepareAtALinkedRoot(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change    map[string]string
		have, not []string
	}{
		"inputs match": {map[string]string{"web/src/a.ts": "export const a = 2\n"}, []string{"l0-ran"}, []string{"prepare-ran"}},
		"lock differs": {map[string]string{"web/src/a.ts": "export const a = 2\n",
			"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n"}, []string{"l0-ran", "prepare-ran"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, nodeSeed())
			master, pre := warmNode(t, w)
			w.env.Policy.ProjectCacheDir = master
			log := checkNodeLog(t, w, []string{pre, "install", "--frozen-lockfile"}, "echo l0-ran", c.change)
			mustHave(t, log, c.have...)
			mustNot(t, log, c.not...)
		})
	}
}
