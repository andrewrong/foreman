package draft

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/privguard/fake"
)

// realMarker stands for a production value: the test judge refuses any sample
// that holds it, naming the field and never the value.
const realMarker = "REAL-ACCT-7731"

func testJudge(string, string) Judge {
	return func(data []byte, keep []string) error {
		if bytes.Contains(data, []byte(realMarker)) && !slices.Contains(keep, "account") {
			if validate.SampleFormat(string(data)) == "txt" {
				return &fake.Refusal{Problems: []string{"line 2: number"}}
			}
			return &fake.Refusal{Problems: []string{"$.account"}}
		}
		return nil
	}
}

// test:draft-sample-judged-by-format (D-666): JSON and JSONL go to the judge
// and so does other text, except database output (D-669). Only a Refusal's places are repeated: any other error may hold a
// value of the sample. A keep name the sample lacks is said as such.
func TestDraftSampleJudgedByFormat(t *testing.T) {
	calls := 0
	j := testJudge("", "")
	check := SampleCheck(func(d []byte, keep []string) error { calls++; return j(d, keep) })
	one := func(kind, sample string, keep ...string) string {
		return strings.Join(check("inputs[0].sample", model.Input{Kind: kind, Sample: sample, Keep: keep}), "\n")
	}
	for _, c := range []struct{ name, kind, sample, want string }{
		{"json", "cli", `{"account":"` + realMarker + `"}`, "$.account"},
		{"jsonl of db rows", "db", "{\"n\":1}\n{\"account\":\"" + realMarker + "\"}\n", "$.account"},
		{"log", "log", "start\nacct " + realMarker + "\n", "line 2: number"},
		{"db text", "db", " account\n---------\n " + realMarker + "\n", "one JSON object per row"},
	} {
		got := one(c.kind, c.sample)
		for _, want := range []string{"inputs[0].sample: E-SPEC.input.fake", c.want} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", c.name, got, want)
			}
		}
		if strings.Contains(got, realMarker) {
			t.Errorf("%s: the message repeats the value: %q", c.name, got)
		}
	}
	if calls != 3 {
		t.Errorf("judge calls: %d, want 3", calls)
	}
	if got := one("db", `{"n":1}`); got != "" {
		t.Errorf("a faked sample: %q", got)
	}
	if got := one("cli", `{"x":[{"account":"`+realMarker+`"}]}`, "account"); got != "" {
		t.Errorf("keep did not reach the judge: %q", got)
	}
	if got := one("db", "{\"n\":1}\n{\"m\":1}\n", "m", realMarker); !strings.Contains(got, "keep entry 2 names no field of the sample") || strings.Contains(got, realMarker) {
		t.Errorf("a keep name of no field: %q", got)
	}
	leaky := SampleCheck(func([]byte, []string) error { return errors.New("bad byte near " + realMarker) })
	got := strings.Join(leaky("inputs[0].sample", model.Input{Sample: `{}`}), "\n")
	if !strings.Contains(got, "E-SPEC.input.fake") || !strings.Contains(got, "could not read") || strings.Contains(got, realMarker) {
		t.Errorf("another error: %q", got)
	}
}

// test:draft-check-submit-inbox-refuse-unfaked-sample (D-666): check, submit
// and the inbox refuse the same sample; a kept field passes.
func TestDraftCheckSubmitInboxRefuseUnfakedSample(t *testing.T) {
	e := newSubmitEnv(t)
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	in := map[string]any{"name": "rows", "kind": "db", "source": "query", "sample": `{"account":"` + realMarker + `"}`}
	m["inputs"] = []any{in}
	file := writeDraft(t, t.TempDir(), "d.json", m)
	refused := func(what string, code int, out string) {
		t.Helper()
		if code != 1 || !strings.Contains(out, "inputs[0].sample: E-SPEC.input.fake") || strings.Contains(out, realMarker) {
			t.Errorf("%s: code %d:\n%s", what, code, out)
		}
		if !strings.Contains(out, "hint: generate") {
			t.Errorf("%s: no hint:\n%s", what, out)
		}
	}
	code, out, _ := draftCheck(t, file)
	refused("check", code, out)
	code, out = e.submit(file)
	refused("submit", code, out)
	if got := e.pending(); len(got) != 0 {
		t.Fatalf("delivered: %v", got)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.home, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "inbox", "R-foreman-1.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	why, err := os.ReadFile(filepath.Join(e.home, "inbox", "rejected", "R-foreman-1.json.err.txt"))
	if err != nil || !strings.Contains(string(why), "E-SPEC.input.fake") || strings.Contains(string(why), realMarker) {
		t.Fatalf("inbox reasons = %q, %v", why, err)
	}
	in["keep"] = []any{"account"}
	if code, out := e.submit(writeDraft(t, t.TempDir(), "kept.json", m)); code != 0 {
		t.Fatalf("a kept field: code %d:\n%s", code, out)
	}
}

// inventedReal is written the way real values are: the judge must refuse it.
const inventedReal = `{"account":"AB-77310024","balance":12847.33,"status":"open"}`

// sampleDraft is a draft file whose one input holds sample.
func sampleDraft(t *testing.T, in map[string]any) string {
	t.Helper()
	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	m["inputs"] = []any{in}
	return writeDraft(t, t.TempDir(), "d.json", m)
}

// runDraft is the command as the CLI runs it, with the real judge.
func runDraft(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(os.Getenv("FOREMAN_HOME"), newAccFake(t).acc, args, &out, &errb)
	return code, out.String(), errb.String()
}

// test:draft-check-judges-samples-in-production (D-666): the command as the CLI
// runs it has privguard's judge and the home's terms lists. A value written like
// a real one and a kept listed word are refused without being repeated; a
// sample left out with its reason passes.
func TestDraftCheckJudgesSamplesInProduction(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	writeTerms(t, os.Getenv("FOREMAN_HOME"))
	in := map[string]any{"name": "rows", "kind": "db", "source": "query", "sample": inventedReal, "keep": []any{"status"}}
	code, out, errb := runDraft(t, "check", sampleDraft(t, in))
	for _, want := range []string{"inputs[0].sample: E-SPEC.input.fake", "$.account", "$.balance", "hint: generate"} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("code %d, output lacks %q:\n%s%s", code, want, out, errb)
		}
	}
	for _, value := range []string{"AB-77310024", "12847"} {
		if strings.Contains(out+errb, value) {
			t.Errorf("the output repeats %q:\n%s%s", value, out, errb)
		}
	}
	in["sample"] = `{"status":"` + globalWord + `"}`
	code, out, _ = runDraft(t, "check", sampleDraft(t, in))
	if code != 1 || !strings.Contains(out, "E-SPEC.input.fake: the sample is not proven fake at $.status") {
		t.Errorf("a listed word in a kept field: code %d:\n%s", code, out)
	}
	if strings.Contains(out, globalWord) {
		t.Errorf("the output repeats the listed word:\n%s", out)
	}
	in["kind"], in["sample"], in["keep"] = "log", "2026-12-01 login failed for AB-77310024\n", nil
	if code, out, _ := runDraft(t, "check", sampleDraft(t, in)); code != 1 || !strings.Contains(out, "at line 1:") || strings.Contains(out, "AB-77310024") {
		t.Errorf("a text sample: code %d:\n%s", code, out)
	}
	delete(in, "sample")
	in["sample_unavailable"] = "no login in this window, so the log could not be read"
	if code, out, _ := runDraft(t, "check", sampleDraft(t, in)); code != 0 {
		t.Errorf("a reason in place of the sample: code %d:\n%s", code, out)
	}
	example := filepath.Join("..", "..", "..", "skills", "foreman-submit", "example-with-inputs.json")
	if code, out, _ := runDraft(t, "check", example); strings.Contains(out, "E-SPEC.input") {
		t.Errorf("the skill's example: code %d:\n%s", code, out)
	}
}

// test:draft-fake-output-passes-the-check (D-666): what `draft fake` writes,
// from a file or a pipe, holds no real value and passes `draft check`.
func TestDraftFakeOutputPassesTheCheck(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	writeTerms(t, os.Getenv("FOREMAN_HOME"))
	file := filepath.Join(t.TempDir(), "real.json")
	rows := `{"account":"AB-77310024","balance":12847.33,"status":"open"}` + "\n" + `{"account":"CD-55190871","balance":93.5,"status":"closed"}` + "\n"
	if err := os.WriteFile(file, []byte(inventedReal), 0o600); err != nil {
		t.Fatal(err)
	}
	var piped, errb bytes.Buffer
	if code := fakeCommand(HomeJudge, "", strings.NewReader(rows), []string{"--jsonl", "--keep", "status", "-"}, &piped, &errb); code != 0 {
		t.Fatalf("jsonl from a pipe: code %d, %q", code, errb.String())
	}
	code, out, errs := runDraft(t, "fake", "--keep", "status", file)
	if code != 0 {
		t.Fatalf("a file: code %d, %q", code, errs)
	}
	for name, sample := range map[string]string{"file": out, "pipe": piped.String()} {
		for _, value := range []string{"AB-77310024", "CD-55190871", "12847", "93.5"} {
			if strings.Contains(sample, value) {
				t.Errorf("%s: the output still holds %q:\n%s", name, value, sample)
			}
		}
		if !strings.Contains(sample, `"open"`) {
			t.Errorf("%s: the kept field changed:\n%s", name, sample)
		}
		in := map[string]any{"name": "rows", "kind": "db", "source": "query", "sample": sample, "keep": []any{"status"}}
		if code, out, _ := runDraft(t, "check", sampleDraft(t, in)); code != 0 {
			t.Errorf("%s: check refuses the output: code %d:\n%s", name, code, out)
		}
	}
}

// test:draft-fake-refuses-without-output (D-666): when it cannot give a sample
// the check accepts, it writes nothing to stdout and repeats no value.
func TestDraftFakeRefusesWithoutOutput(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.json")
	for _, c := range []struct {
		name  string
		stdin string
		args  []string
		code  int
		want  string
	}{
		{"a kept value that is no plain word", `{"id":"` + realMarker + `"}`, []string{"--keep", "id", "-"}, 1, "$.id"},
		{"a keep name of no field", `{"a":1}`, []string{"--keep", realMarker, "-"}, 1, "keep entry 1 names no field"},
		{"broken JSON", `{"a":"` + realMarker, []string{"-"}, 1, "not a JSON document"},
		{"rows without --jsonl", "{\"a\":1}\n{\"a\":\"" + realMarker + "\"}\n", []string{"-"}, 1, "--jsonl"},
		{"JSON as text", `{"a":"` + realMarker + `"}`, []string{"--text", "-"}, 1, "without --text"},
		{"broken JSON as text", `{"a":"` + realMarker, []string{"--text", "-"}, 1, "holds JSON"},
		{"no UTF-8", "\xff 12345", []string{"--text", "-"}, 1, "not UTF-8"},
		{"text with keep", "", []string{"--text", "--keep", "a", "-"}, 2, "usage:"},
		{"both formats", "", []string{"--jsonl", "--text", "-"}, 2, "usage:"},
		{"no input", "", []string{"--jsonl"}, 2, "usage:"},
		{"two inputs", "", []string{"-", "-"}, 2, "usage:"},
		{"unknown flag", "", []string{"--nope", "-"}, 2, "usage:"},
		{"missing file", "", []string{missing}, 2, "gone.json"},
	} {
		var out, errb bytes.Buffer
		code := fakeCommand(HomeJudge, "", strings.NewReader(c.stdin), c.args, &out, &errb)
		if code != c.code || !strings.Contains(errb.String(), c.want) || out.Len() != 0 || strings.Contains(errb.String(), realMarker) {
			t.Errorf("%s: code %d, stdout %q, stderr %q", c.name, code, out.String(), errb.String())
		}
	}
}
