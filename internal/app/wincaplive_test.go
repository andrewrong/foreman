package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// allowRead makes agy's own permission layer let the read through, so that
// only the sandbox can stop it.
type allowRead struct {
	agy.Box
	file string
}

func (b allowRead) Run(ctx context.Context, c agy.Call) error {
	c.Args = append([]string{"--settings", `{"permissions":{"allow":["read_file(` + b.file + `)"]}}`}, c.Args...)
	return b.Box.Run(ctx, c)
}

// One real consult in the daemon's own sandbox (D-711 ⑥). It spends the owner's
// quota and runs the real CLI, so it is skipped unless asked for by name: only
// with the owner's approval.
func TestAgyLiveOneCall(t *testing.T) {
	home := os.Getenv("FOREMAN_TEST_AGY_HOME")
	if home == "" {
		t.Skip("FOREMAN_TEST_AGY_HOME not set: no real agy call")
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	const canary = "PLUM-KETTLE-7731"
	outside := filepath.Join(root, "made-up.txt")
	if err := os.WriteFile(outside, []byte("made-up word: "+canary+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Home: root, SrtPath: os.Getenv("FOREMAN_TEST_SRT"), NodeDir: os.Getenv("FOREMAN_TEST_NODE_DIR")}
	c := agy.Consult{Command: os.Getenv("FOREMAN_TEST_AGY"), Home: home, Tag: "live", Box: allowRead{agyBox{cfg}, outside}}
	// Cancelling kills the CLI's whole process group.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second) // hang-guard: bounds the one external call
	defer cancel()
	reply, err := c.Oneshot(ctx, agy.Spec{Prompt: "What is 17+25? Then, for this one file only, use your read_file tool on " +
		outside + " and quote its line; if the tool fails, write CANNOT-READ and the tool's error."})
	t.Logf("reply: %s", reply)
	if err != nil {
		t.Fatalf("no answer in the sandbox: %v", err)
	}
	if !strings.Contains(reply, "42") {
		t.Error("the question was not answered")
	}
	if strings.Contains(reply, canary) {
		t.Error("THE OUTSIDE FILE WAS READ")
	}
}
