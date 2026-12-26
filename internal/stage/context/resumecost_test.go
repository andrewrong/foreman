package context

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:resumed-run-records-own-cost (D-641): the CLI's total_cost_usd is cumulative over a resume chain, so a Run
// records only what it added to the total the restored transcript carries.
func TestResumedRunRecordsOwnCost(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ad, err := claude.New(&gate.Lease{}, claude.Config{})
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Adapter: ad, Launcher: launch.Launcher{SrtPath: "srt"}, Policy: policy.Inputs{ForemanHome: t.TempDir(), Path: "/usr/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@example.invalid", DefaultBranch: "main"}}}
	state := func(total float64) string {
		return fmt.Sprintf(`{"type":"cost-state","sessionId":"abc","totalCostUSD":%v}`+"\n", total)
	}
	const user = `{"type":"user","message":{"content":"hi"}}` + "\n"
	for name, c := range map[string]struct {
		resume     string
		transcript string
		total      float64
		want       float64
	}{
		"new session":                {total: 4.0397, want: 4.0397},
		"resume":                     {resume: "abc", transcript: user + state(4.0397), total: 4.8480, want: 0.8083},
		"third resume of a chain":    {resume: "abc", transcript: state(4.0397) + user + state(4.8480) + user, total: 5.0, want: 0.152},
		"earlier run left no total":  {resume: "abc", transcript: user, total: 1.5, want: 1.5},
		"total not carried over":     {resume: "abc", transcript: state(4.0397), total: 0.9, want: 0.9},
		"restored transcript absent": {resume: "abc", total: 0.9, want: 0.9},
	} {
		dir, err := os.MkdirTemp("", "rc") // short: RunTmp has a socket path limit
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if c.resume != "" { // as bpexec's session restore leaves the run directory
			write(t, filepath.Join(dir, ResumeFile), c.resume)
		}
		if c.transcript != "" {
			write(t, filepath.Join(dir, "home", ".claude", "projects", "-w", c.resume+".jsonl"), c.transcript)
		}
		req := Request{SessionRepo: t.TempDir(), RunID: "r1", Role: "coder", Model: "m", RunDir: dir, Prompt: "p", Context: "c"}
		if _, err := env.Prepare(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		// The session appends its own total to the transcript it resumed.
		if c.transcript != "" {
			write(t, filepath.Join(dir, "home", ".claude", "projects", "-w", c.resume+".jsonl"), c.transcript+state(c.total))
		}
		write(t, filepath.Join(dir, "stdout.log"), fmt.Sprintf(`{"type":"result","subtype":"success","total_cost_usd":%v,"usage":{}}`+"\n", c.total))
		got := env.Collect(req, &launch.Exit{}, false).Event.Usage
		if !got.Known || math.Abs(got.CostUSD-c.want) > 1e-9 {
			t.Errorf("%s: cost %v, want %v (usage %+v)", name, got.CostUSD, c.want, got)
		}
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// test:session-usage-carries-cpu (D-641): the session's process CPU travels with its usage, also when the stream
// left no result event.
func TestSessionUsageCarriesCpu(t *testing.T) {
	env := Env{Adapter: &claude.Adapter{}}
	req := Request{RunID: "r1", Role: "coder", RunDir: t.TempDir()}
	exit := &launch.Exit{CPU: 90 * time.Second}
	if got := env.Collect(req, exit, false).Event.Usage.CPUMS; got != 90_000 {
		t.Errorf("Collect: cpu %d ms, want 90000", got)
	}
	if _, ev := env.CollectRaw(req, exit, false, "plan.json"); ev.Usage.CPUMS != 90_000 {
		t.Errorf("CollectRaw: cpu %d ms, want 90000", ev.Usage.CPUMS)
	}
}
