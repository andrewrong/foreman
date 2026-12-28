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
)

// realMarker stands for a production value: the test judge refuses any sample
// that holds it, naming the place and never the value.
const realMarker = "REAL-ACCT-7731"

func testJudge(string, string) Judge {
	return Judge{
		JSON: func(data []byte, keep []string) error {
			if bytes.Contains(data, []byte(realMarker)) && !slices.Contains(keep, "account") {
				return errors.New("not faked: account")
			}
			return nil
		},
		Text: func(data []byte) error {
			if bytes.Contains(data, []byte(realMarker)) {
				return errors.New("not faked: line 2")
			}
			return nil
		},
	}
}

// test:draft-sample-judged-by-format (D-666): JSON and JSONL go to the JSON
// judge whatever the kind, other text to the text judge; db output as plain
// text is refused. No message repeats a value.
func TestDraftSampleJudgedByFormat(t *testing.T) {
	var sawJSON, sawText int
	j := testJudge("", "")
	check := SampleCheck(Judge{
		JSON: func(d []byte, keep []string) error { sawJSON++; return j.JSON(d, keep) },
		Text: func(d []byte) error { sawText++; return j.Text(d) },
	})
	one := func(kind, sample string, keep ...string) string {
		return strings.Join(check("inputs[0].sample", model.Input{Kind: kind, Sample: sample, Keep: keep}), "\n")
	}
	for _, c := range []struct{ name, kind, sample, want string }{
		{"json", "cli", `{"account":"` + realMarker + `"}`, "account"},
		{"jsonl of db rows", "db", "{\"n\":1}\n{\"account\":\"" + realMarker + "\"}\n", "account"},
		{"log", "log", "start\nacct " + realMarker + "\n", "line 2"},
		{"db text", "db", " account\n---------\n " + realMarker + "\n", "one JSON object per row"},
		{"invented db text is refused too", "db", " account\n---------\n abc\n", "one JSON object per row"},
	} {
		got := one(c.kind, c.sample)
		for _, want := range []string{"inputs[0].sample: E-SPEC.input.fake", c.want, "foreman draft fake", "hand-edit"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", c.name, got, want)
			}
		}
		if strings.Contains(got, realMarker) {
			t.Errorf("%s: the message repeats the value: %q", c.name, got)
		}
	}
	if sawJSON != 2 || sawText != 1 {
		t.Errorf("judge calls: json %d, text %d", sawJSON, sawText)
	}
	for _, c := range []struct{ kind, sample string }{{"db", `{"n":1}`}, {"log", "start\nok\n"}} {
		if got := one(c.kind, c.sample); got != "" {
			t.Errorf("a faked %s sample: %q", c.kind, got)
		}
	}
	if got := one("cli", `{"account":"`+realMarker+`"}`, "account"); got != "" {
		t.Errorf("keep did not reach the judge: %q", got)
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

// test:draft-check-judges-samples-in-production (D-666): the command as the CLI
// runs it has a judge; an unfaked sample never passes silently.
func TestDraftCheckJudgesSamplesInProduction(t *testing.T) {
	m := skillExample(t, "example-draft.json")
	m["inputs"] = []any{map[string]any{"name": "rows", "kind": "cli", "source": "tool", "sample": `{"account":"` + realMarker + `"}`}}
	var out, errb bytes.Buffer
	code := Run("", newAccFake(t).acc, []string{"check", writeDraft(t, t.TempDir(), "d.json", m)}, &out, &errb)
	if code != 1 || !strings.Contains(out.String(), "E-SPEC.input.fake") || strings.Contains(out.String(), realMarker) {
		t.Fatalf("code %d:\n%s%s", code, out.String(), errb.String())
	}
}

// test:draft-fake-refuses-until-built (D-666): the command reads its arguments
// and input but, with no generator yet, writes nothing a pipe could take for a
// faked sample, and repeats none of the input.
func TestDraftFakeRefusesUntilBuilt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(file, []byte(`{"account":"`+realMarker+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"file", []string{"--keep", "status", "--keep", "kind", file}, 1, "cannot generate"},
		{"stdin jsonl", []string{"--jsonl", "-"}, 1, "cannot generate"},
		{"text", []string{"--text", "-"}, 1, "--text is not available"},
		{"both formats", []string{"--jsonl", "--text", "-"}, 2, "usage:"},
		{"no input", []string{"--jsonl"}, 2, "usage:"},
		{"two inputs", []string{file, file}, 2, "usage:"},
		{"unknown flag", []string{"--nope", "-"}, 2, "usage:"},
		{"missing file", []string{file + ".gone"}, 2, "in.json.gone"},
	} {
		var out, errb bytes.Buffer
		code := fakeCommand(strings.NewReader(realMarker+"\n"), c.args, &out, &errb)
		if code != c.code || !strings.Contains(errb.String(), c.want) || out.Len() != 0 || strings.Contains(errb.String(), realMarker) {
			t.Errorf("%s: code %d, stdout %q, stderr %q", c.name, code, out.String(), errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := Run("", newAccFake(t).acc, []string{"fake", file}, &out, &errb); code != 1 || out.Len() != 0 || !strings.Contains(errb.String(), "cannot generate") {
		t.Errorf("through Run: code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
}
