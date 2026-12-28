package draft

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/privguard"
)

// realValues are invented values written the way real ones are, one per kind of
// data; assembled at run time, so the repository holds none of them.
func realValues() map[string]string {
	bank := "acme-" + "bank.io"
	return map[string]string{
		"email":         "zhang.wei@" + bank,
		"phone":         "+86 138" + "1234 5678",
		"ip":            "52.14." + "201.9",
		"ipv6":          "2606:4700:" + ":6810:84e5",
		"url":           "https://portal." + bank + "/u/88123?session=k9QzT3",
		"domain":        "billing." + bank,
		"uuid":          "9b2f61c4-7a1e-" + "4c0d-9d35-8e6a1f2b7c90",
		"created_at":    "2026-11-23T14:37:09+08:00",
		"date":          "2026-11-23",
		"account":       "6222" + "021001116245",
		"account_id":    "ACCT-" + "77310024",
		"api_token":     "gh" + "p_" + "Ab3dE5gH7jK9mN1pQ3sT5vW7yZ2bC4dF6hJ8",
		"pass" + "word": "Tr0ub4" + "dor&3xQ!",
		"path":          "/Us" + "ers/zhangwei/ledger.csv",
	}
}

// realRecord is one JSON object of the real values, and amounts.
func realRecord() (string, []string) {
	var fields, values []string
	for name, v := range realValues() {
		fields = append(fields, strconv.Quote(name)+":"+strconv.Quote(v))
		values = append(values, v)
	}
	fields = append(fields, `"amount":128734.56`, `"balance":-9021.07`, `"user_id":48213377`, `"status":"open"`)
	return "{" + strings.Join(fields, ",") + "}", append(values, "128734", "9021.07", "48213377")
}

// realRows is n JSONL rows that differ, so the fakes go past their first
// numbers.
func realRows(record string, n int) string {
	var rows strings.Builder
	for i := range n {
		k := strconv.Itoa(10 + i)
		rows.WriteString(strings.NewReplacer("zhang.wei", "user"+k, "201.9", "201."+k, "1234 5678", "1234 56"+k,
			"77310024", "773100"+k, "48213377", "482133"+k, "128734.56", "1287"+k+".56", "14:37:09", "14:"+k+":09").Replace(record) + "\n")
	}
	return rows.String()
}

// test:draft-fake-output-passes-privacy-gates (D-666): a faked sample of every
// kind of private data passes `draft check`, the inbox and both push scans, so
// no gate refuses what `draft fake` writes; the real values still are refused.
func TestDraftFakeOutputPassesPrivacyGates(t *testing.T) {
	e := newSubmitEnv(t)
	writeTerms(t, e.home)
	record, values := realRecord()
	dir := t.TempDir()
	samples := map[string]string{}
	for name, c := range map[string]struct {
		input string
		flags []string
	}{"one.fake.json": {record, nil}, "rows.fake.jsonl": {realRows(record, 20), []string{"--jsonl"}}} {
		src := filepath.Join(dir, "real-"+name)
		testkit.WriteFile(t, src, c.input)
		code, out, errb := runDraft(t, append(append([]string{"fake", "--keep", "status"}, c.flags...), src)...)
		if code != 0 {
			t.Fatalf("%s: draft fake: code %d, %q", name, code, errb)
		}
		for _, v := range values {
			if strings.Contains(out, v) {
				t.Errorf("%s still holds %q:\n%s", name, v, out)
			}
		}
		samples[name] = out
	}

	m := skillExample(t, "example-draft.json")
	m["req_id"] = "R-foreman-1"
	var inputs []any
	for name, s := range samples {
		inputs = append(inputs, map[string]any{"name": name, "kind": "http", "source": "api", "sample": s, "keep": []any{"status"}})
	}
	m["inputs"] = inputs
	file := writeDraft(t, t.TempDir(), "d.json", m)
	if code, out, _ := runDraft(t, "check", file); code != 0 {
		t.Errorf("draft check: code %d:\n%s", code, out)
	}
	inboxAccepts(t, e, file)

	// The coder copies the samples into testdata and foreman pushes.
	if err := pushScans(t, e.home, samples); err != nil {
		t.Errorf("faked samples refused by a push scan: %v", err)
	}
	var real bytes.Buffer
	real.WriteString(record + "\n")
	if err := pushScans(t, e.home, map[string]string{"copied.fake.json": real.String()}); err == nil {
		t.Error("a real record named .fake.json passed the push scans")
	}
}

// pushScans commits files under testdata and runs foreman's push gate and
// privguard's pre-push check of a public repository over that commit.
func pushScans(t *testing.T, home string, files map[string]string) error {
	t.Helper()
	repo := testkit.ShortDir(t, "gate")
	git := func(args ...string) string {
		t.Helper()
		return testkit.Git(t, repo, args...)
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	for name, s := range files {
		testkit.WriteFile(t, filepath.Join(repo, "testdata", name), s)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "add samples")
	head := strings.TrimSpace(git("rev-parse", "HEAD"))
	paths := schema.TermsPaths(home, "foreman")
	if err := (privguard.PushGate{TermsPath: paths[0], ProjectTermsPath: paths[1]}).Check(context.Background(), repo, base, head); err != nil {
		return err
	}
	terms, err := privguard.LoadTermsAll(paths...)
	if err != nil {
		t.Fatal(err)
	}
	return privguard.PushCheck{Terms: terms, NoMarkers: true}.Check(context.Background(), repo,
		[]privguard.PushRef{{LocalRef: "refs/heads/main", LocalID: head, RemoteRef: "refs/heads/main", RemoteID: base}})
}

// inboxAccepts has the daemon's inbox, with the real judge and privacy check,
// take the draft file.
func inboxAccepts(t *testing.T, e *submitEnv, file string) {
	t.Helper()
	home, clk := e.home, clock.NewFake(time.Unix(1_800_000_000, 0))
	inbox := lifecycle.New(lifecycle.Deps{DB: e.db, Engine: state.NewEngine(clk, state.Config{}), Clock: clk, Home: home, Files: Files(home),
		L0Env: func(p string) validate.LocalEnv {
			return validate.LocalEnv{PrivacyCheck: PrivacyCheck(home, p), SampleCheck: SampleCheck(HomeJudge(home, p))}
		},
		Names:   func() []string { return []string{"foreman"} },
		Resolve: func(string) (string, bool) { return "foreman", true }})
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, filepath.Join(home, "inbox", "R-foreman-1.json"), string(raw))
	if _, err := inbox.Inbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "inbox", "done", "R-foreman-1.json")); err != nil {
		why, _ := os.ReadFile(filepath.Join(home, "inbox", "rejected", "R-foreman-1.json.err.txt"))
		t.Errorf("inbox refused: %s", why)
	}
}
