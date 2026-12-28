package validate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func exampleDraft(t *testing.T, name string) model.Draft {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", "foreman-submit", name))
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDraft(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func draftErrs(d model.Draft) string {
	p, _, _ := Draft(d)
	return strings.Join(p, "\n")
}

// test:draft-inputs-optional (D-522): a requirement without external input has
// no inputs field, or an empty one, and is judged exactly as before.
func TestDraftInputsOptional(t *testing.T) {
	d := exampleDraft(t, "example-draft.json")
	if len(d.Inputs) != 0 || len(d.Assumptions) != 0 {
		t.Fatalf("the plain example must not carry inputs: %+v", d)
	}
	if p := draftErrs(d); p != "" {
		t.Errorf("no inputs: %s", p)
	}
	d.Inputs = []model.Input{}
	d.Assumptions = []string{}
	if p := draftErrs(d); p != "" {
		t.Errorf("empty inputs: %s", p)
	}
}

// test:draft-input-sample-required (D-522)
func TestDraftInputSampleRequired(t *testing.T) {
	d := exampleDraft(t, "example-draft.json")
	d.Inputs = []model.Input{{Name: "usage", Kind: "cli", Source: "usagetool status --json"}}
	p := draftErrs(d)
	if !strings.Contains(p, "E-SPEC.input.sample") || !strings.Contains(p, "usage") {
		t.Errorf("an input with neither sample nor sample_unavailable must be rejected naming it: %q", p)
	}
	d.Inputs[0].Sample = "   \n"
	if p := draftErrs(d); !strings.Contains(p, "E-SPEC.input.sample") {
		t.Errorf("a blank sample is no sample: %q", p)
	}
	d.Inputs[0].Sample = `{"a":1}`
	if p := draftErrs(d); p != "" {
		t.Errorf("a sample: %s", p)
	}
	d.Inputs[0].Sample, d.Inputs[0].SampleUnavailable = "", "no login in this window"
	if p := draftErrs(d); p != "" {
		t.Errorf("sample_unavailable with a reason: %s", p)
	}
}

// test:draft-input-size-cap (D-522): 32 KiB per sample, 128 KiB in all.
func TestDraftInputSizeCap(t *testing.T) {
	d := exampleDraft(t, "example-draft.json")
	in := func(n int) model.Input {
		return model.Input{Name: "big", Kind: "log", Source: "foreman prod log", Sample: strings.Repeat("x", n)}
	}
	d.Inputs = []model.Input{in(MaxInputSample)}
	if p := draftErrs(d); p != "" {
		t.Errorf("a sample at the cap: %s", p)
	}
	d.Inputs = []model.Input{in(MaxInputSample + 1)}
	if p := draftErrs(d); !strings.Contains(p, "E-SPEC.input.size") {
		t.Errorf("a sample over the cap: %q", p)
	}
	d.Inputs = []model.Input{in(MaxInputSample), in(MaxInputSample), in(MaxInputSample), in(MaxInputSample), in(1)}
	if p := draftErrs(d); !strings.Contains(p, "E-SPEC.input.size") || !strings.Contains(p, "total") {
		t.Errorf("samples over the total cap: %q", p)
	}
	d.Inputs = d.Inputs[:4]
	if p := draftErrs(d); p != "" {
		t.Errorf("samples at the total cap: %s", p)
	}
}

// test:draft-inputs-reach-spec (D-522): the accepted draft's inputs and
// assumptions are stored in the requirement's spec, where the coder's brief is
// read from.
func TestDraftInputsReachSpec(t *testing.T) {
	d := exampleDraft(t, "example-with-inputs.json")
	problems, req, _ := Draft(d)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if len(req.Spec.Inputs) != 2 || req.Spec.Inputs[0].Sample == "" || req.Spec.Inputs[1].SampleUnavailable == "" || len(req.Spec.Assumptions) != 2 {
		t.Errorf("spec lost the inputs: %+v", req.Spec)
	}
}

// test:draft-sample-check-every-input (D-666): DraftFor hands every input that
// has a sample to SampleCheck, bundle parts included, and reports its problems.
func TestDraftSampleCheckEveryInput(t *testing.T) {
	var got []string
	env := LocalEnv{SampleCheck: func(field string, in model.Input) []string {
		got = append(got, field+"="+in.Sample+"/"+strings.Join(in.Keep, ","))
		return []string{field + ": E-SPEC.input.fake: refused"}
	}}
	inputs := []model.Input{{Name: "a", Kind: "cli", Sample: "s1", Keep: []string{"status"}},
		{Name: "b", Kind: "cli", SampleUnavailable: "no login"}, {Name: "c", Kind: "log", Sample: "s3"}}
	p, _, _ := DraftFor(model.Draft{Inputs: inputs}, env)
	want := []string{"inputs[0].sample=s1/status", "inputs[2].sample=s3/"}
	if !slices.Equal(got, want) {
		t.Fatalf("checked %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(p, "\n"), "inputs[2].sample: E-SPEC.input.fake") {
		t.Errorf("problems lack the check's: %q", p)
	}
	got = nil
	p, _, _ = DraftFor(model.Draft{Parts: []model.Draft{{Inputs: inputs[:1]}, {Inputs: inputs[2:]}}}, env)
	if !slices.Equal(got, []string{want[0], "inputs[0].sample=s3/"}) {
		t.Fatalf("parts: checked %q", got)
	}
	if !strings.Contains(strings.Join(p, "\n"), "部分 2：inputs[0].sample: E-SPEC.input.fake") {
		t.Errorf("part problem not attributed: %q", p)
	}
}

// test:sample-format-by-content (D-666): the format picks the judge and the
// file extension.
func TestSampleFormatByContent(t *testing.T) {
	for sample, want := range map[string]string{
		`{"a":1}`:                     "json",
		"[\n {\"a\":1}\n]\n":          "json",
		"{\"a\":1}\n{\"a\":2}\n\n":    "jsonl",
		"1\n2\n":                      "jsonl",
		"\"a\"\n\"b\"\n":              "jsonl",
		"{\"a\":1}\nnot json\n":       "txt",
		" id | total\n----+-------\n": "txt",
		`{"a":`:                       "txt",
	} {
		if got := SampleFormat(sample); got != want {
			t.Errorf("SampleFormat(%q) = %q, want %q", sample, got, want)
		}
	}
}
