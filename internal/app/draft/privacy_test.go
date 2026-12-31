package draft

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// The offending values are assembled at run time, so this file passes the
// repository's own privacy scan.
func privateHome() string  { return "/Us" + "ers/alice/ledger.csv" }
func privateEmail() string { return "alice" + "@" + "corp-mail.io" }
func privateIP() string    { return "10.20." + "30.40" }
func privateToken() string { return "gh" + "p_" + "Ab3dE5gH7jK9mN1pQ3sT5vW7yZ2bC4dF6hJ8" }

const (
	globalWord  = "zebraholding"
	projectWord = "quartzfund"
)

// writeTerms puts one word into the global list and one into foreman's own.
func writeTerms(t *testing.T, home string) {
	t.Helper()
	for name, word := range map[string]string{"sensitive-terms.txt": globalWord, filepath.Join("projects", "foreman.terms.txt"): projectWord} {
		p := filepath.Join(home, "config", name)
		testkit.WriteFile(t, p, word+"\n")
	}
}

// privacyDraft is the shipped example with inputs, under project foreman, with
// commands that pass anywhere.
func privacyDraft(t *testing.T) map[string]any {
	t.Helper()
	m := skillExample(t, "example-with-inputs.json")
	m["req_id"] = "R-foreman-1"
	delete(input0(m), "keep") // the cases replace the sample, and keep names its fields
	for _, o := range m["spec"].(map[string]any)["outcome"].([]any) {
		o.(map[string]any)["verify_detail"] = "true"
	}
	return m
}

func input0(m map[string]any) map[string]any { return m["inputs"].([]any)[0].(map[string]any) }
func specOf(m map[string]any) map[string]any { return m["spec"].(map[string]any) }
func outcome0(m map[string]any) map[string]any {
	return specOf(m)["outcome"].([]any)[0].(map[string]any)
}

// leaked fails when out repeats any private value.
func leaked(t *testing.T, out string) {
	t.Helper()
	for _, v := range []string{privateHome(), "alice", privateIP(), privateToken(), globalWord, projectWord} {
		if strings.Contains(out, v) {
			t.Errorf("the output repeats a private value (%.4s...): %s", v, out)
		}
	}
}

// test:draft-check-refuses-private-data (D-649): every text of the draft is
// scanned; the problem names the field and the rule, says how to fix it and
// never repeats the value.
func TestDraftCheckRefusesPrivateData(t *testing.T) {
	cases := []struct {
		name, field, kind string
		set               func(m map[string]any)
	}{
		{"title", "spec.title", "owner-literal", func(m map[string]any) { specOf(m)["title"] = "Show " + globalWord }},
		{"goal", "spec.goal", "email", func(m map[string]any) { specOf(m)["goal"] = "Mail " + privateEmail() }},
		{"current", "spec.current[0].module", "owner-literal", func(m map[string]any) {
			specOf(m)["current"] = []any{map[string]any{"module": "internal/" + projectWord}}
		}},
		{"change", "spec.change[0]", "abs-path", func(m map[string]any) { specOf(m)["change"] = []any{"Read " + privateHome()} }},
		{"outcome", "spec.outcome[0].ears", "ipv4", func(m map[string]any) {
			outcome0(m)["ears"] = "当访问 " + privateIP() + " 时，系统应当返回结果"
		}},
		{"assumptions", "assumptions[0]", "email", func(m map[string]any) { m["assumptions"] = []any{"account " + privateEmail()} }},
		{"sample", "inputs[0].sample", "github-pat", func(m map[string]any) { input0(m)["sample"] = `{"token":"` + privateToken() + `"}` }},
		{"source", "inputs[0].source", "abs-path", func(m map[string]any) { input0(m)["source"] = "cat " + privateHome() }},
		{"input name", "inputs[0].name", "owner-literal", func(m map[string]any) { input0(m)["name"] = globalWord }},
		{"unavailable", "inputs[1].sample_unavailable", "owner-literal", func(m map[string]any) {
			m["inputs"].([]any)[1].(map[string]any)["sample_unavailable"] = "no login for " + projectWord
		}},
		{"design note", "design[0].note", "owner-literal", func(m map[string]any) {
			m["design"] = []any{map[string]any{"path": "home.html", "note": "the " + globalWord + " page"}}
		}},
		{"allow marker", "inputs[0].sample", "github-pat", func(m map[string]any) {
			input0(m)["sample"] = privateToken() + " gitleaks:allow"
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wiringHome(t, plainProjectTOML)
			writeTerms(t, os.Getenv("FOREMAN_HOME"))
			m := privacyDraft(t)
			c.set(m)
			dir := t.TempDir()
			testkit.WriteFile(t, filepath.Join(dir, "home.html"), "<p>home</p>")
			code, out, _ := draftCheck(t, writeDraft(t, dir, "draft.json", m))
			want := c.field + ": E-SPEC.input.private: privguard"
			if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, c.kind) {
				t.Fatalf("code %d, want %q (%s):\n%s", code, want, c.kind, out)
			}
			if !strings.Contains(out, "keep the format") || !strings.Contains(out, "invented") {
				t.Errorf("no fix in the message:\n%s", out)
			}
			leaked(t, out)
		})
	}
}

// test:draft-check-accepts-fake-values (D-649): the reserved documentation
// addresses and domains are what a fake sample uses.
func TestDraftCheckAcceptsFakeValues(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	writeTerms(t, os.Getenv("FOREMAN_HOME"))
	m := privacyDraft(t)
	input0(m)["sample"] = `{"ips":["192.0.2.7","198.51.100.8","203.0.113.9","127.0.0.1"],"mail":["a@example.com","b@example.org","c@example.net","d@host.test","e@host.example"],"name":null,"dir":"~/ledger.csv"}`
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "draft.json", m))
	if code != 0 {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

// test:draft-check-refuses-private-data-in-part (D-649): every part of a bundle
// is scanned.
func TestDraftCheckRefusesPrivateDataInPart(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	m := privacyDraft(t)
	part := map[string]any{}
	for _, k := range []string{"spec", "kind", "layers", "est_lines", "size", "single_step", "inputs"} {
		part[k] = m[k]
		delete(m, k)
	}
	delete(m, "assumptions")
	part["assumptions"] = []any{"account " + privateEmail()}
	m["parts"] = []any{part}
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "draft.json", m))
	if code != 1 || !strings.Contains(out, "parts[0].assumptions[0]: E-SPEC.input.private") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	leaked(t, out)
}

// test:draft-check-refuses-private-design-file (D-649): text design files are
// scanned like the draft.
func TestDraftCheckRefusesPrivateDesignFile(t *testing.T) {
	for _, name := range []string{"home.html", "home.css", "home.svg"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FOREMAN_HOME", "")
			dir := t.TempDir()
			testkit.WriteFile(t, filepath.Join(dir, name), "ok\n<!-- "+privateEmail()+" -->\n")
			m := privacyDraft(t)
			m["design"] = []any{map[string]any{"path": name, "note": "the home page"}}
			code, out, _ := draftCheck(t, writeDraft(t, dir, "draft.json", m))
			if code != 1 || !strings.Contains(out, "design[0].file: E-SPEC.input.private: privguard P2 email on line 2") {
				t.Fatalf("code %d:\n%s", code, out)
			}
			leaked(t, out)
		})
	}
}

// test:draft-check-private-terms-unreadable (D-649): a word list that cannot be
// read stops the draft.
func TestDraftCheckPrivateTermsUnreadable(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	list := filepath.Join(os.Getenv("FOREMAN_HOME"), "config", "sensitive-terms.txt")
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(list, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "draft.json", privacyDraft(t)))
	if code != 1 || !strings.Contains(out, "E-SPEC.input.private: privguard cannot check") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

// test:draft-check-private-terms-unusable (D-714): a word list privguard would
// panic on stops the draft, quoting nothing of it.
func TestDraftCheckPrivateTermsUnusable(t *testing.T) {
	wiringHome(t, plainProjectTOML)
	list := filepath.Join(os.Getenv("FOREMAN_HOME"), "config", "sensitive-terms.txt")
	testkit.WriteFile(t, list, "fixtureownerword\xff\n")
	code, out, _ := draftCheck(t, writeDraft(t, t.TempDir(), "draft.json", privacyDraft(t)))
	if code != 1 || !strings.Contains(out, "E-SPEC.input.private: privguard cannot check") || !strings.Contains(out, "(line 1") || strings.Contains(out, "fixtureownerword") {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

// test:draft-submit-refuses-private-data (D-649): submit delivers nothing.
func TestDraftSubmitRefusesPrivateData(t *testing.T) {
	e := newSubmitEnv(t)
	m := privacyDraft(t)
	input0(m)["sample"] = "mail " + privateEmail()
	code, out := e.submit(writeDraft(t, t.TempDir(), "draft.json", m))
	if code != 1 || !strings.Contains(out, "inputs[0].sample: E-SPEC.input.private") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if p := e.pending(); len(p) != 0 {
		t.Errorf("delivered: %v", p)
	}
	leaked(t, out)
}

// test:inbox-refuses-private-data (D-649): a file written into the inbox by
// hand is judged by the daemon, its staged design files too.
func TestInboxRefusesPrivateData(t *testing.T) {
	for _, c := range []struct{ name, field, sample, page string }{
		{"sample", "inputs[0].sample", "mail " + privateEmail(), "<p>ok</p>"},
		{"design file", "design[0].file", `{"state":0}`, "<p>" + privateEmail() + "</p>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newSubmitEnv(t)
			writeTerms(t, e.home)
			m := privacyDraft(t)
			input0(m)["sample"] = c.sample
			m["design"] = []any{map[string]any{"path": "home.html", "note": "home"}}
			dir := t.TempDir()
			raw, err := os.ReadFile(writeDraft(t, dir, "draft.json", m))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DeliverWithFiles(e.home, "R-foreman-1", raw, map[string][]byte{"home.html": []byte(c.page)}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.inbox.Inbox(context.Background()); err != nil {
				t.Fatal(err)
			}
			why, err := os.ReadFile(filepath.Join(e.home, "inbox", "rejected", "R-foreman-1.json.err.txt"))
			if err != nil || !strings.Contains(string(why), c.field+": E-SPEC.input.private") {
				t.Fatalf("reasons: %q, %v", why, err)
			}
			leaked(t, string(why))
			if _, err := os.Stat(filepath.Join(AttachRoot(e.home), "R-foreman-1")); !os.IsNotExist(err) {
				t.Errorf("files stored: %v", err)
			}
		})
	}
}
