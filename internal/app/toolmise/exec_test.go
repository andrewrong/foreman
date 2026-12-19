package toolmise

import (
	"context"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// D-536 from the entry point to the visible effect: the real ExecMise and
// ExecRunner against a fake mise program and a hook script. The hook receives
// exactly <argv...> <tool> <version> <install dir>, without a shell, after the
// install, and the table changes last; mise's stderr noise is not the version.
// test:toolmise-real-exec-install-hook-table
func TestToolmiseRealExecInstallHookTable(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	mise := filepath.Join(dir, "mise")
	script := "#!/bin/sh\n" +
		"echo \"mise $*\" >> '" + log + "'\n" +
		"case \"$1\" in\n" +
		"latest) echo 'mise WARN a newer mise is available' >&2\n" +
		"  if [ \"$2\" = go ]; then echo 1.27.6; else echo 9.9.9; fi ;;\n" +
		"where) echo '/installs/'\"$2\" ;;\n" +
		"esac\n"
	hook := filepath.Join(dir, "hook")
	hookScript := "#!/bin/sh\n" +
		"echo \"hook argc=$#\" >> '" + log + "'\n" +
		"for a in \"$@\"; do echo \"arg=$a\" >> '" + log + "'; done\n"
	for p, body := range map[string]string{mise: script, hook: hookScript} {
		if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	clk := clock.NewFake(time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC))
	tbl := newStore(t, clk)
	for _, tool := range toolver.Tools() {
		if err := tbl.Set(tool, "9.9.9"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.Set("go", "1.27.5"); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Clock:       clk,
		Mise:        ExecMise{Bin: mise},
		Hook:        ExecRunner{},
		Table:       tbl,
		StatePath:   filepath.Join(dir, "state.json"),
		PostInstall: []string{hook, "two words; $(touch " + filepath.Join(dir, "shell-ran") + ")"},
	}
	if err := New(cfg).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.HasPrefix(l, "mise latest") {
			lines = append(lines, l)
		}
	}
	want := []string{
		"mise install go@1.27.6",
		"mise where go@1.27.6",
		"hook argc=4",
		"arg=" + "two words; $(touch " + filepath.Join(dir, "shell-ran") + ")",
		"arg=go",
		"arg=1.27.6",
		"arg=/installs/go@1.27.6",
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("calls\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(filepath.Join(dir, "shell-ran")); err == nil {
		t.Fatal("the hook argument went through a shell")
	}
	if v, _ := tbl.Get("go"); v != "1.27.6" {
		t.Fatalf("table go = %q, want 1.27.6", v)
	}
	for _, tool := range toolver.Tools()[1:] {
		if v, _ := tbl.Get(tool); v != "9.9.9" {
			t.Fatalf("table %s = %q, want it unchanged at 9.9.9", tool, v)
		}
	}
}

// D-536: a mise that exits non-zero is an error of that call, with its stderr.
// test:toolmise-exec-failure-reports-stderr
func TestToolmiseExecFailureReportsStderr(t *testing.T) {
	dir := t.TempDir()
	mise := filepath.Join(dir, "mise")
	if err := os.WriteFile(mise, []byte("#!/bin/sh\necho 'no such tool: nope' >&2\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := ExecMise{Bin: mise}.Install(context.Background(), "nope", "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "no such tool: nope") {
		t.Fatalf("err %v, want it to carry mise's stderr", err)
	}
}
