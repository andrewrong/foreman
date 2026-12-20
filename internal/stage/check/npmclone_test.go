package check

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fakeNpmCi is the warm-up and prepare npm: prints prepare-ran, leaves a tree with a .bin link.
const fakeNpmCi = "#!/bin/sh\necho prepare-ran\nmkdir -p node_modules/dep node_modules/.bin\n" +
	"echo 'module.exports = 42' > node_modules/dep/index.js\nln -s ../dep/cli.js node_modules/.bin/dep\n"

const npmL0 = `cat node_modules/dep/index.js; test -L node_modules && echo node_modules-is-a-l''ink; ` +
	`test -L node_modules/.bin/dep && echo bin-link-''ok; echo s > node_modules/dep/s && echo wrote-into-''tree`

// test:check-clones-npm-node-modules (D-554): a checkout whose npm inputs match the
// warm cache runs no npm ci; the L0 command finds the warmed packages and .bin link
// in a real, writable node_modules.
func TestCheckClonesNpmNodeModules(t *testing.T) {
	t.Parallel()
	seed := nodeSeed()
	seed["web/package-lock.json"] = "{}"
	w := newWorldSeeded(t, nil, seed)
	npm := filepath.Join(w.root, "bin", "npm")
	testkit.WriteFileMode(t, npm, fakeNpmCi, 0o700)
	w.env.Policy.Path = filepath.Dir(npm) + ":/usr/bin:/bin"                                   // the warm-up's PATH: same tool identity
	cp := func(src, dst string) error { return exec.Command("/bin/cp", "-R", src, dst).Run() } // clonefile stand-in
	w.env.Launcher = launch.Launcher{PassThrough: true, CloneDir: cp}
	w.env.Policy.ProjectCacheDir = warmLangs(t, w, seed, w.env.Policy.Path,
		launch.LangWarm{Lang: "typescript", Dir: "web", Commands: [][]string{{"npm", "ci"}}})
	log := checkNodeLog(t, w, []string{npm, "ci", "--offline"}, npmL0, map[string]string{"web/src/a.ts": "export const a = 2\n"})
	mustHave(t, log, "module.exports = 42", "bin-link-ok", "wrote-into-tree")
	mustNot(t, log, "prepare-ran", "node_modules-is-a-link")
}
