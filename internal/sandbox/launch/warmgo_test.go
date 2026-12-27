package launch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// The warm-up compiles the tools go.mod declares, with cgo on and off (D-656):
// a command that then builds them, run with
// the Go caches of the staged version, compiles nothing and reads the warm
// module cache.
func TestWarmBuildsGoTools(t *testing.T) {
	t.Parallel()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fwg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src := filepath.Join(root, "cache"), filepath.Join(root, "src")
	deny := filepath.Join(root, "deny")
	if err := errors.Join(os.MkdirAll(master, 0o700), os.MkdirAll(deny, 0o700)); err != nil {
		t.Fatal(err)
	}
	// The tool is another module, so "build ./..." does not compile it.
	writeTree(t, src, map[string]string{
		"go.mod":              "module example.com/m\n\ngo 1.24\n\ntool example.com/toolmod/gen\n\nrequire example.com/toolmod v0.0.0\n\nreplace example.com/toolmod => ./toolmod\n",
		"m.go":                "package m\n",
		"toolmod/go.mod":      "module example.com/toolmod\n\ngo 1.24\n",
		"toolmod/gen/main.go": "package main\n\nimport \"net\"\n\nfunc main() { _, _ = net.Interfaces() }\n",
	})
	path := filepath.Dir(goBin) + ":/usr/bin:/bin"
	build := `go build -x -o /dev/null tool 2>"$GOLANGCI_LINT_CACHE/default.log" && ` +
		`CGO_ENABLED=0 go build -x -o /dev/null tool 2>"$GOLANGCI_LINT_CACHE/nocgo.log" && ` +
		`go env GOMODCACHE >"$GOLANGCI_LINT_CACHE/modcache"`
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path,
		Langs: []LangWarm{{Lang: "golangci-lint", Dir: ".", GoCaches: true,
			Caches:   map[string]string{"GOLANGCI_LINT_CACHE": "golangci-lint"},
			Commands: [][]string{{"sh", "-c", build}}}},
		Sandbox: &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, GoFlags: policy.DefaultGoFlags, DenyWrite: []string{deny}, SessionGit: policy.SessionGit{Name: "a", Email: "a@example.invalid", DefaultBranch: "main"}}}})
	if err != nil || len(res.LangFailed) != 0 {
		t.Fatalf("warm: %v %v\n%s", err, res.LangFailed, res.Log)
	}
	lint := filepath.Join(master, warmDirName, "golangci-lint")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(lint, name))
		if err != nil {
			t.Fatalf("%v\n%s", err, res.Log)
		}
		return string(b)
	}
	for _, name := range []string{"default.log", "nocgo.log"} {
		if log := read(name); strings.Contains(log, "/compile ") {
			t.Errorf("%s: the warm-up left packages of the tool to compile:\n%s", name, log)
		}
	}
	if mod := strings.TrimSpace(read("modcache")); !strings.HasSuffix(mod, "/gomodcache") || !strings.Contains(mod, "/cache/") {
		t.Errorf("GOMODCACHE = %q, want the warm version's", mod)
	}
}
