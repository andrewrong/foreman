package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

const (
	goodSHA     = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	validResult = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok","commits":["` + goodSHA + `"],
 "acceptance":[{"id":"A1","result":"pass","evidence":"t"}],
 "discoveries":[{"kind":"answer","text":"x","evidence":{"file":"nope"}}]}`
	invalidResult = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok","commits":["abc"],
 "acceptance":[{"id":"A1","result":"pass","evidence":"t"}]}`
)

func writeResult(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "result.json")
	if body != "" && os.WriteFile(p, []byte(body), 0o600) != nil {
		t.Fatal("cannot write the fixture")
	}
	return p
}

func TestResultCheckCommandExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	good := writeResult(t, validResult)
	if code := run([]string{"result", "check", good}, &out, &errb); code != 0 {
		t.Fatalf("valid file: exit %d, %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "will be dropped") {
		t.Errorf("the dropped discovery is not reported as a warning: %q", errb.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"result", "check", writeResult(t, invalidResult)}, &out, &errb); code != 1 {
		t.Fatalf("invalid file: exit %d", code)
	}
	if !strings.Contains(errb.String(), "40-character") {
		t.Errorf("message not readable: %q", errb.String())
	}
	errb.Reset()
	if code := run([]string{"result", "check", writeResult(t, "")}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "missing") {
		t.Errorf("missing file: exit %d, %q", code, errb.String())
	}
	if code := run([]string{"result", "check"}, &out, &errb); code != 2 {
		t.Errorf("no path: exit %d, want 2", code)
	}
}

// buildForeman compiles this command so a hook can run it as a session does.
func buildForeman(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "foreman")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func TestStopHookBlocksInvalidResultThenReleases(t *testing.T) {
	bin := buildForeman(t)
	fake := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "claude"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+":"+os.Getenv("PATH"))
	adapter, err := claude.New(&gate.Lease{}, claude.Config{
		Validator: bin,
		ReadFile:  func(string) ([]byte, error) { return []byte("prompt"), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	runDir := t.TempDir()
	inv, err := adapter.BuildInvocation(api.RunSpec{
		RunID: "R-1/S1/r1", Role: api.RoleCoder, Model: "m", MaxTurns: 5, Timeout: time.Minute,
		RunDir: runDir, PromptFiles: []string{"p"}, AcceptanceIDs: []string{"A1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks struct {
			Stop []struct{ Hooks []struct{ Command string } }
		}
	}
	for i, a := range inv.Argv {
		if a == "--settings" {
			if err := json.Unmarshal([]byte(inv.Argv[i+1]), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	hook := settings.Hooks.Stop[0].Hooks[0].Command
	runHook := func() (int, string) {
		cmd := exec.Command("sh", "-c", hook)
		cmd.Stdin = strings.NewReader(`{"hook_event_name":"Stop"}`)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), stderr.String()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, stderr.String()
	}
	result := filepath.Join(runDir, "result.json")

	if code, msg := runHook(); code != 2 || !strings.Contains(msg, "missing") {
		t.Fatalf("no result.json: exit %d, %q; want a block (2) naming the missing file", code, msg)
	}
	if err := os.WriteFile(result, []byte(invalidResult), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, msg := runHook(); code != 2 || !strings.Contains(msg, "40-character") {
		t.Fatalf("invalid result: exit %d, %q", code, msg)
	}
	if code, _ := runHook(); code != 2 {
		t.Fatalf("third stop attempt: exit %d, want 2", code)
	}
	if code, _ := runHook(); code != 0 {
		t.Fatalf("after %d blocks the session must be let go, exit %d", maxStopBlocks, code)
	}
	if err := os.Remove(result + ".stop-blocks"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(result, []byte(validResult), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, msg := runHook(); code != 0 {
		t.Fatalf("valid result blocked: exit %d, %q", code, msg)
	}
}
