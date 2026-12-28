package draft

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/testkit"
)

// realLog is an invented log written the way a real one is, and the values in
// it that no accepted sample may hold.
func realLog() (string, []string) {
	v := realValues()
	values := []string{v["email"], v["ip"], v["uuid"], v["account"], v["domain"], "77310024", "128734"}
	return "2026-11-23T14:37:09+08:00 WARN login " + v["email"] + " from " + v["ip"] + " failed\n" +
		"2026-11-23 14:38:01 request " + v["uuid"] + " host " + v["domain"] + " url " + v["url"] + "\n" +
		"account " + v["account"] + " order 77310024 amount 128734.56 phone " + v["phone"] + "\n", values
}

// textDraft is a draft file whose one input is the text sample.
func textDraft(t *testing.T, sample string) string {
	t.Helper()
	return sampleDraft(t, map[string]any{"name": "app.log", "kind": "log", "source": "foreman prod p log", "sample": sample})
}

// test:draft-fake-text-passes-privacy-gates (D-669): what `draft fake --text`
// writes holds none of the values, says that names are not replaced, and passes
// `draft check`, the inbox and the push scans; the real log passes none.
func TestDraftFakeTextPassesPrivacyGates(t *testing.T) {
	e := newSubmitEnv(t)
	writeTerms(t, e.home)
	log, values := realLog()
	src := filepath.Join(t.TempDir(), "real.log")
	testkit.WriteFile(t, src, log)
	code, out, errb := runDraft(t, "fake", "--text", src)
	if code != 0 {
		t.Fatalf("draft fake --text: code %d, %q", code, errb)
	}
	if !strings.Contains(out, "WARN login ") || !strings.Contains(out, " failed\n") {
		t.Errorf("the words of the log are gone:\n%s", out)
	}
	if !strings.Contains(errb, "names of people, companies and projects are not replaced") {
		t.Errorf("no warning about names: %q", errb)
	}
	for _, v := range values {
		if strings.Contains(out, v) {
			t.Errorf("the output still holds %q:\n%s", v, out)
		}
	}
	code, refused, _ := runDraft(t, "check", textDraft(t, log))
	for _, want := range []string{"inputs[0].sample: E-SPEC.input.fake", "at line 1:", "draft fake --text", "names of people"} {
		if code != 1 || !strings.Contains(refused, want) {
			t.Errorf("the real log: code %d, output lacks %q:\n%s", code, want, refused)
		}
	}
	for _, v := range values {
		if strings.Contains(refused, v) {
			t.Errorf("the refusal repeats %q:\n%s", v, refused)
		}
	}
	file := textDraft(t, out)
	if code, checked, _ := runDraft(t, "check", file); code != 0 {
		t.Errorf("draft check: code %d:\n%s", code, checked)
	}
	inboxAccepts(t, e, file)
	if err := pushScans(t, e.home, map[string]string{"app.fake.txt": out}); err != nil {
		t.Errorf("the faked log is refused by a push scan: %v", err)
	}
}

// test:draft-structured-not-judged-as-text (D-669): the text judge does not know a
// name, so a sample that holds JSON never goes to it: whole JSON and JSONL are
// judged by their fields, and JSON that does not parse is refused.
func TestDraftStructuredNotJudgedAsText(t *testing.T) {
	const name = "Zhang Weiming"
	record := `{"owner":"` + name + `"}`
	check := SampleCheck(HomeJudge("", ""))
	for what, sample := range map[string]string{
		"truncated":                `{"owner":"` + name + `","items":[`,
		"trailing comma":           `{"owner":"` + name + `",}`,
		"a header before the rows": " row_to_json\n" + record + "\n" + record + "\n(2 rows)\n",
		"objects run together":     record + record,
		"a fragment":               "  \"owner\": \"" + name + "\",\n  \"n\": 1\n",
		"inside a log line":        "INFO reply body=" + record + " status ok\n",
		"a truncated list":         `["` + name + `","x"`,
		"lines of strings":         "\"" + name + "\"\n\"" + name + "\"\n",
		"a byte order mark":        "\ufeff" + record,
		"escaped in a string":      `INFO body="{\"owner\":\"` + name + `\"}"`,
	} {
		got := strings.Join(check("inputs[0].sample", model.Input{Kind: "log", Sample: sample}), "\n")
		if !strings.Contains(got, "E-SPEC.input.fake") || strings.Contains(got, name) {
			t.Errorf("%s: %q", what, got)
		}
	}
	for what, sample := range map[string]string{
		"a log with brackets": "[INFO] started\n[WARN] retry: disk busy\n",
		"words in quotes":     "error: \"disk\" is busy, see {name}\n",
	} {
		if got := check("inputs[0].sample", model.Input{Kind: "log", Sample: sample}); len(got) != 0 {
			t.Errorf("%s: %q", what, got)
		}
	}
	if got := strings.Join(check("inputs[0].sample", model.Input{Kind: "log", Sample: "ok\n", Keep: []string{"owner"}}), "\n"); !strings.Contains(got, "keep applies to JSON") {
		t.Errorf("keep on a text: %q", got)
	}
}

// test:draft-faked-text-reaches-coder-as-txt (D-669): a stored faked log is
// handed to the session as .fake.txt, a real one under its plain name.
func TestDraftFakedTextReachesCoderAsTxt(t *testing.T) {
	home := os.Getenv("FOREMAN_HOME")
	log, _ := realLog()
	inputs := rows.InputSamples([]model.Input{
		{Name: "faked", Kind: "log", Sample: "2000-01-01 00:00:00 WARN disk busy\n"},
		{Name: "real", Kind: "log", Sample: log},
	}, SampleCheck(HomeJudge(home, "")))
	var refs []ctxmd.InputRef
	for _, i := range inputs {
		refs = append(refs, ctxmd.InputRef{Name: i.Name, Kind: i.Kind, Sample: i.Sample, Proven: i.Proven})
	}
	refs = ctxmd.WithInputPaths("/run/r1", refs)
	for i, want := range []string{"/run/r1/inputs/01-faked.fake.txt", "/run/r1/inputs/02-real"} {
		if refs[i].Path != want {
			t.Errorf("input %d: path %q, want %q", i, refs[i].Path, want)
		}
	}
}
