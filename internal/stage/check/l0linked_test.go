package check

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// sessionWarmVersion starts a process through the launcher the way a coder
// session is started (the warm node_modules is linked in) and returns the warm
// version it was told about.
func sessionWarmVersion(t *testing.T, w *world, repo string) string {
	t.Helper()
	in := w.env.Policy
	in.SessionRepo, in.RunTmp = repo, w.req().RunDir
	testkit.Mkdir(t, in.RunTmp)
	pol, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ex, err := launch.Launcher{PassThrough: true}.Run(context.Background(), pol,
		[]string{"sh", "-c", `printf %s "$FOREMAN_WARM_VERSION"`}, launch.IO{Stdout: &out, Stderr: &out})
	if err != nil || ex.Code != 0 {
		t.Fatalf("session start = %+v, %v\n%s", ex, err, out.String())
	}
	return out.String()
}

// test:l0-script-skips-linked-install (D-673): the L0 script of a session
// skips the prepare install the check stage skips, by the same judgment taken
// when the script runs: a lock file or package.json the session edited after
// its start runs the install again.
func TestL0ScriptSkipsLinkedInstall(t *testing.T) {
	prof := model.Profile{Lang: "typescript", Markers: []string{"package.json"}, RequireAlso: []string{"tsconfig.json"}, Exts: []string{".ts"},
		Prepare: [][]string{{"pnpm", "install", "--frozen-lockfile"}},
		L0:      [][]string{{"sh", "-c", "echo l0-ran"}}}
	for name, c := range map[string]struct {
		edit    map[string]string // written after the session started
		noEnv   bool              // a session started before the variable existed
		install bool
	}{
		"inputs match":                 {},
		"lock edited in the session":   {edit: map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies: {}\n"}, install: true},
		"member package.json edited":   {edit: map[string]string{"web/package.json": `{"name":"web","dependencies":{"x":"1"}}`}, install: true},
		"session without the variable": {noEnv: true, install: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorldSeeded(t, nil, nodeSeed())
			master, pre := warmNode(t, w)
			w.env.Policy.ProjectCacheDir = master
			repo, _ := scriptRepo(t, nodeSeed(), map[string]string{"web/src/a.ts": "export const a = 2\n"})
			ver := sessionWarmVersion(t, w, repo)
			if ver == "" || !strings.HasPrefix(ver, master) {
				t.Fatalf("the session was not told its warm version: %q", ver)
			}
			if c.noEnv {
				ver = ""
			}
			t.Setenv("FOREMAN_WARM_VERSION", ver)
			t.Setenv("PATH", filepath.Dir(pre)+string(os.PathListSeparator)+os.Getenv("PATH"))
			testkit.WriteFiles(t, repo, c.edit)
			out, code, runDir := runScript(t, repo, ScriptRequest{Profiles: []model.Profile{prof}})
			log := testkit.ReadFile(t, filepath.Join(runDir, L0CheckLog))
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			mustHave(t, log, "l0-ran", "(web) pnpm install --frozen-lockfile")
			if ran := strings.Contains(log, "prepare-ran"); ran != c.install {
				t.Errorf("install ran = %v, want %v\n%s", ran, c.install, log)
			}
		})
	}
}

// failingScript runs a script whose named pnpm invocations fail and returns the
// run directory the result gate reads.
func failingScript(t *testing.T, cmds ...[]string) string {
	t.Helper()
	bin := t.TempDir()
	testkit.WriteFileMode(t, filepath.Join(bin, "pnpm"), "#!/bin/sh\nexit 1\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	repo, _ := scriptRepo(t, map[string]string{"a.txt": "a"}, map[string]string{"b.txt": "b"})
	_, code, runDir := runScript(t, repo, ScriptRequest{Commands: cmds, Enforce: true})
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	return runDir
}

// test:l0-waiver-names-the-command (D-673): a waiver covers the commands it
// names, not every command of a tool: "pnpm" alone covers nothing, naming the
// install does not cover a failed vitest, and the refusal says what to write.
func TestL0WaiverNamesTheCommand(t *testing.T) {
	runDir := failingScript(t, []string{"pnpm", "install", "--frozen-lockfile", "--offline"}, []string{"pnpm", "exec", "vitest", "related", "--run", "x.ts"})
	for waiver, missing := range map[string][]string{
		"pnpm fails in the sandbox":                                      {"`pnpm install`", "`pnpm exec vitest`"},
		"(web) pnpm install --frozen-lockfile --offline: sandbox denial": {"`pnpm exec vitest`"},
	} {
		problem, _ := L0Gate(context.Background(), runDir, waiver)
		for _, m := range append(missing, "l0_waiver", "a tool name alone") {
			if !strings.Contains(problem, m) {
				t.Errorf("waiver %q: problem lacks %q: %q", waiver, m, problem)
			}
		}
	}
	both := "pnpm install is denied by the sandbox; pnpm exec vitest fails on the base too"
	if problem, _ := L0Gate(context.Background(), runDir, both); problem != "" {
		t.Errorf("a waiver naming both was refused: %q", problem)
	}
	// A session started before this change recorded the tool name only.
	if err := os.WriteFile(filepath.Join(runDir, L0StateFile), []byte(`{"pass":false,"failed":["pnpm"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if problem, _ := L0Gate(context.Background(), runDir, "pnpm install fails in the sandbox"); problem != "" {
		t.Errorf("an old state was refused: %q", problem)
	}
}

func TestToolKeyNamesTheCommand(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"pnpm install --frozen-lockfile --offline": "pnpm install",
		"pnpm exec tsc --noEmit":                   "pnpm exec tsc",
		"pnpm --dir web exec eslint a.ts":          "pnpm --dir web exec eslint",
		"pnpm run build":                           "pnpm run build",
		"npm ci --offline":                         "npm ci",
		"npm test":                                 "npm test",
		"yarn run lint":                            "yarn run lint",
		"bun x tsc":                                "bun x tsc",
		"uv sync --frozen":                         "uv sync",
		"uv run --frozen ruff check a.py":          "uv run --frozen ruff",
		"cargo clippy --workspace -- -D warnings":  "cargo clippy",
		"env A=1 go test -p 4 ./...":               "go test",
		"golangci-lint run ./...":                  "golangci-lint",
		"bash scripts/check.sh":                    "bash scripts/check.sh",
		"make lint":                                "make lint",
		"pytest -q":                                "pytest",
	} {
		if got := toolKey(strings.Fields(in)); got != want {
			t.Errorf("toolKey(%q) = %q, want %q", in, got, want)
		}
	}
	if got := toolKey([]string{"sh", "-c", "echo a && exit 1"}); got != "sh" {
		t.Errorf("sh -c = %q", got)
	}
}
