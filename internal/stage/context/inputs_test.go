package context

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func withInputs(role string) Input {
	in := sample()
	in.Role = role
	in.Inputs = WithInputPaths("/run/r1", []InputRef{
		{Name: "usage-json", Kind: "cli", Source: "usagetool status --json", CapturedAt: "2026-12-18T08:30:00Z", Sample: `{"w":[]}`},
		{Name: "usage-error", Kind: "cli", Unavailable: "needs a login"},
	})
	in.Assumptions = []string{"the tool never prints a header"}
	return in
}

// test:context-names-real-input-samples (D-522): the coder is told where each
// real sample is and that its tests must use it; the reviewer is told to check
// that they do; an unavailable sample says so; no inputs, no section.
func TestContextNamesRealInputSamples(t *testing.T) {
	coder := Render(withInputs("coder"))
	at := idx(coder, "## Real input samples")
	if at < 0 {
		t.Fatalf("no samples section:\n%s", coder)
	}
	sec := coder[at:]
	for _, want := range []string{"/run/r1/inputs/01-usage-json", "usagetool status --json", "2026-12-18T08:30:00Z", "must use them", "disabled entries", "no sample, needs a login", "## Unverified assumptions", "the tool never prints a header"} {
		if !strings.Contains(sec, want) {
			t.Errorf("coder context lacks %q:\n%s", want, sec)
		}
	}
	if strings.Contains(coder, `{"w":[]}`) {
		t.Error("the sample body belongs in the file, not in context.md")
	}
	rev := Render(withInputs("reviewer"))
	for _, want := range []string{"## Real input samples", "/run/r1/inputs/01-usage-json", "Check that the tests", "is a finding", "## Unverified assumptions"} {
		if !strings.Contains(rev, want) {
			t.Errorf("reviewer context lacks %q:\n%s", want, rev)
		}
	}
	plain := Render(sample())
	if strings.Contains(plain, "Real input samples") || strings.Contains(plain, "Unverified assumptions") {
		t.Error("a requirement without inputs got the sections")
	}
}

// test:prepare-writes-input-samples (D-522): Prepare writes each sample
// verbatim to its path in the run directory.
func TestPrepareWritesInputSamples(t *testing.T) {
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
	dir, err := os.MkdirTemp("", "in")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	body := "{\"windows\":[{\"id\":\"5h\",\"enabled\":false}]}\n"
	_, err = env.Prepare(context.Background(), Request{SessionRepo: t.TempDir(), RunID: "r1", Role: "coder", Model: "m", RunDir: dir,
		Prompt: "P", Context: "C", Inputs: WithInputPaths(dir, []InputRef{{Name: "usage json", Sample: body}, {Name: "none", Unavailable: "x"}})})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "inputs", "01-usage_json")); err != nil || string(b) != body {
		t.Errorf("sample file: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "inputs", "02-none")); err == nil {
		t.Error("an unavailable sample must not leave a file")
	}
}

// test:context-marks-faked-samples (D-666): only a sample the judge passed gets
// a .fake.<format> name and leave to be copied; any other keeps its plain name,
// which cannot look faked, and is not to be copied.
func TestContextMarksFakedSamples(t *testing.T) {
	in := sample()
	in.Role = "coder"
	in.Inputs = WithInputPaths("/run/r1", []InputRef{
		{Name: "usage.json", Kind: "cli", Sample: `{"w":[]}`, Proven: true},
		{Name: "rows", Kind: "db", Sample: "{\"a\":1}\n{\"a\":2}\n", Proven: true},
		{Name: "log", Kind: "log", Sample: "ok\n", Proven: true},
		{Name: "old.fake.json", Kind: "cli", Sample: `{"w":[]}`},
	})
	for i, want := range []string{"/run/r1/inputs/01-usage.fake.json", "/run/r1/inputs/02-rows.fake.jsonl",
		"/run/r1/inputs/03-log.fake.txt", "/run/r1/inputs/04-old_fake.json"} {
		if got := in.Inputs[i].Path; got != want {
			t.Errorf("path %d = %q, want %q", i, got, want)
		}
	}
	for _, role := range []string{"coder", "reviewer"} {
		in.Role = role
		lines := strings.Split(Render(in), "\n")
		line := func(path string) string {
			for _, l := range lines {
				if strings.Contains(l, path) {
					return l
				}
			}
			t.Fatalf("%s: no line names %s", role, path)
			return ""
		}
		if l := line("01-usage.fake.json"); !strings.Contains(l, "faked, may be copied unchanged") {
			t.Errorf("%s: proven: %q", role, l)
		}
		l := line("04-old_fake.json")
		if !strings.Contains(l, "not proven fake") || !strings.Contains(l, "invented fixture of the same shape") || strings.Contains(l, "may be copied") {
			t.Errorf("%s: unproven: %q", role, l)
		}
	}
}
