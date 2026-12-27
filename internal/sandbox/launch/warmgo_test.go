package launch

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// moduleProxy writes a file GOPROXY serving module@v0.1.0 with files.
func moduleProxy(t *testing.T, dir, module string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := z.Create(module + "@v0.1.0/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	writeTree(t, filepath.Join(dir, module, "@v"), map[string]string{
		"list": "v0.1.0\n", "v0.1.0.info": `{"Version":"v0.1.0"}`, "v0.1.0.mod": files["go.mod"], "v0.1.0.zip": buf.String(),
	})
}

func runGo(t *testing.T, goBin, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command(goBin, args...)
	cmd.Dir, cmd.Env = dir, env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
}

// toolProject writes a module whose go.mod tool is gen/main.go of a module
// served by a file proxy, and tidies it.
func toolProject(t *testing.T, toolMain string) (root string, w Warm, goBin, path string) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	root, err = os.MkdirTemp(testkit.ShortRoot(), "fwg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src, proxy := filepath.Join(root, "cache"), filepath.Join(root, "src"), filepath.Join(root, "proxy")
	if err := os.MkdirAll(master, 0o700); err != nil {
		t.Fatal(err)
	}
	moduleProxy(t, proxy, "example.com/toolmod", map[string]string{
		"go.mod":      "module example.com/toolmod\n\ngo 1.24\n",
		"gen/main.go": toolMain,
		"lib/lib.go":  "package lib\n\nimport \"net\"\n\nfunc Use() { _, _ = net.Interfaces() }\n",
	})
	writeTree(t, src, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.24\n\ntool example.com/toolmod/gen\n\nrequire example.com/toolmod v0.1.0\n",
		"m.go":   "package m\n",
	})
	path = filepath.Dir(goBin) + ":/usr/bin:/bin"
	environ := []string{"GOPROXY=file://" + proxy, "GOSUMDB=off"}
	setup := append([]string{"PATH=" + path, "HOME=" + root, "GOCACHE=" + filepath.Join(root, "setup"), "GOMODCACHE=" + filepath.Join(root, "setupmod"),
		"GOFLAGS=-modcacherw", "GOTOOLCHAIN=local"}, environ...)
	runGo(t, goBin, src, setup, "mod", "tidy") // go.sum
	return root, Warm{Master: master, Src: src, Commit: "c1", Path: path, Environ: func() []string { return environ }}, goBin, path
}

const toolMain = "package main\n\nimport \"example.com/toolmod/lib\"\n\nfunc main() { lib.Use() }\n"

// test:warm-builds-go-tools (D-659): after a warm-up, "go tool <name>" run as a
// session runs it (GOFLAGS -trimpath, which "go tool" ignores; the warm module
// cache read in place; a private GOCACHE over the warm one) compiles nothing
// but the tool's main package.
func TestWarmBuildsGoTools(t *testing.T) {
	t.Parallel()
	root, w, goBin, path := toolProject(t, toolMain)
	master, src := w.Master, w.Src
	res, err := WarmCache(context.Background(), w)
	if err != nil {
		t.Fatalf("warm: %v\n%s", err, res.Log)
	}
	live, err := LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	warm, overlay := filepath.Join(master, live), filepath.Join(root, "run")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	session := []string{"PATH=" + path, "HOME=" + root, "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off",
		"GOFLAGS=" + policy.DefaultGoFlags, "GOMODCACHE=" + filepath.Join(warm, goModCacheName), "GOCACHE=" + overlay,
		"GOCACHEPROG=" + exe + " " + policy.FlagGoCacheProg, policy.EnvGoCacheBase + "=" + filepath.Join(warm, goCacheName)}
	runGo(t, goBin, src, session, "tool", "gen")
	var compiled []string
	err = filepath.WalkDir(overlay, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, "-d") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if bytes.HasPrefix(b, []byte("!<arch>")) {
			compiled = append(compiled, p)
		}
		return rerr
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(compiled) > 1 {
		t.Errorf("go tool compiled %d packages over the warm cache, want only the main package\n%s", len(compiled), res.Log)
	}
}

// test:warm-logs-failed-step (D-659): a warm step that may fail without failing
// the warm-up says so in one log line naming the step and its error.
func TestWarmLogsFailedStep(t *testing.T) { // not parallel: swaps slog's default
	_, w, _, _ := toolProject(t, "package main\n\nfunc main() { undefined() }\n")
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	res, err := WarmCache(context.Background(), w)
	if err != nil || !res.Warmed {
		t.Fatalf("warm: %v\n%s", err, res.Log)
	}
	want := `msg="warm step failed: the cache is only slower" master=` + w.Master + ` step="[build -o /dev/null tool]" err="exit status 1"`
	if !strings.Contains(buf.String(), want) {
		t.Errorf("log = %q, want %q", buf.String(), want)
	}
}
