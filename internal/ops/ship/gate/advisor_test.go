package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/ops/ship"
)

// fnAdvisor answers each call with a function of the prompt it received and
// records every prompt (the content the model client really gets).
type fnAdvisor struct {
	mu      sync.Mutex
	prompts []string
	fn      func(call int, prompt string) (string, error)
}

func (f *fnAdvisor) Oneshot(_ context.Context, s claude.OneshotSpec) (claude.OneshotResult, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, s.Prompt)
	n := len(f.prompts)
	f.mu.Unlock()
	text, err := f.fn(n, s.Prompt)
	return claude.OneshotResult{Text: text}, err
}

func (f *fnAdvisor) all() string { return strings.Join(f.prompts, "\n=====\n") }

// bigBranch changes a test file, a spec file and several large source files so
// one brief cannot hold them.
func bigBranch(t *testing.T) (*repo, ship.GateInput, map[string]string) {
	r := newRepo(t)
	files := map[string]string{
		"a/w_test.go":   "package a\n\nimport \"testing\"\n\nfunc TestWidgetMarker(t *testing.T) {}\n",
		"spec/notes.md": "MARKER-notes\n",
	}
	for i := 0; i < 4; i++ {
		files[fmt.Sprintf("a/big%d.go", i)] = fmt.Sprintf("package a\n\nfunc Big%d() int { return %d }\n", i, i) +
			strings.Repeat(fmt.Sprintf("// filler for big%d\n", i), 300)
	}
	in := r.branch("task/big", "add big things", files)
	r.merge(in)
	r.g.Config.AdvisorBatchBytes = 6000
	return r, in, files
}

// test:ship-advisor-complete-input (D-334): the full diff of every changed file,
// tests and spec included, reaches the model in batches that each fit the
// per-call limit; nothing is truncated and the verdicts are combined.
func TestShipAdvisorCompleteInput(t *testing.T) {
	r, in, files := bigBranch(t)
	ad := &fnAdvisor{fn: func(call int, _ string) (string, error) {
		if call == 2 {
			return `FINDING {"file":"a/big1.go","symbol":"Big1","line":3,"rule":"1","reason":"dup"}` + "\nVERDICT: BLOCK", nil
		}
		return "fine\nVERDICT: PASS", nil
	}}
	r.g.Config.Advisor = ad
	err := r.g.advise(context.Background(), in)
	if len(ad.prompts) < 3 {
		t.Fatalf("batches = %d, want several", len(ad.prompts))
	}
	for i, p := range ad.prompts {
		if len(p) > 6000+2500 { // limit plus the fixed prompt header
			t.Errorf("batch %d is %d bytes, over the per-call limit", i, len(p))
		}
		if strings.Contains(p, "truncated") {
			t.Errorf("batch %d claims truncation", i)
		}
	}
	got := ad.all()
	for f := range files {
		if !strings.Contains(got, "diff --git a/"+f+" b/"+f) {
			t.Errorf("changed file %s never reached the model", f)
		}
	}
	for i := 0; i < 4; i++ { // every line of every large file is delivered
		if n := strings.Count(got, fmt.Sprintf("+// filler for big%d\n", i)); n != 300 {
			t.Errorf("big%d filler lines delivered = %d, want 300", i, n)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "a/big1.go") {
		t.Errorf("a verified finding in one batch must block the branch: %v", err)
	}
}

// test:ship-advisor-drops-unverifiable (D-334): a finding whose file is not in
// the branch, or whose symbol is nowhere in it, is dropped and listed; only
// verified findings block, and a BLOCK backed by nothing verified does not.
func TestShipAdvisorDropsUnverifiable(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/v", "add widget", map[string]string{
		"a/w.go":      "package a\n\nfunc Widget() int { return 5 }\n",
		"a/w_test.go": "package a\n\nimport \"testing\"\n\nfunc TestWidget(t *testing.T) {}\n",
	})
	r.merge(in)
	ctx := context.Background()
	ad := &fnAdvisor{}
	r.g.Config.Advisor = ad

	ad.fn = func(int, string) (string, error) {
		return strings.Join([]string{
			`FINDING {"file":"a/w_test.go","symbol":"TestPrepareSourceUsesFetcher","line":9,"rule":"4","reason":"fake test"}`,
			`FINDING {"file":"a/nowhere.go","symbol":"Widget","line":1,"rule":"1","reason":"no such file"}`,
			`FINDING {"file":"","symbol":"","line":0,"rule":"1","reason":"no file"}`,
			"VERDICT: BLOCK",
		}, "\n"), nil
	}
	if err := r.g.advise(ctx, in); err != nil {
		t.Errorf("only unverifiable findings must not block: %v", err)
	}
	out := r.out.String()
	for _, want := range []string{"dropped: unverifiable", "TestPrepareSourceUsesFetcher", "a/nowhere.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	r.out.Reset()
	ad.fn = func(int, string) (string, error) {
		return strings.Join([]string{
			`FINDING {"file":"a/w_test.go","symbol":"TestPrepareSourceUsesFetcher","line":9,"rule":"4","reason":"fake"}`,
			`FINDING {"file":"a/w_test.go","symbol":"TestWidget","line":5,"rule":"4","reason":"asserts nothing"}`,
			"VERDICT: BLOCK",
		}, "\n"), nil
	}
	err := r.g.advise(ctx, in)
	if err == nil || !strings.Contains(err.Error(), "TestWidget") || strings.Contains(err.Error(), "TestPrepareSourceUsesFetcher") {
		t.Errorf("verified finding must block and the fake one must not be in the block: %v", err)
	}
	if !strings.Contains(r.out.String(), "dropped: unverifiable") {
		t.Errorf("fake finding not listed as dropped:\n%s", r.out)
	}
}

// test:ship-advisor-incomplete (D-334): when a batch fails, or the reply has no
// verdict, the branch is INCOMPLETE (未完整评审): it never blocks and never
// reports PASS, even when the other batches passed.
func TestShipAdvisorIncomplete(t *testing.T) {
	r, in, _ := bigBranch(t)
	r.g.Config.Advisor = &fnAdvisor{fn: func(call int, _ string) (string, error) {
		if call == 2 {
			return "", errors.New("boom")
		}
		return "fine\nVERDICT: PASS", nil
	}}
	if err := r.g.advise(context.Background(), in); err != nil {
		t.Errorf("INCOMPLETE must not block: %v", err)
	}
	out := r.out.String()
	if !strings.Contains(out, "INCOMPLETE") || !strings.Contains(out, "未完整评审") || strings.Contains(out, "VERDICT: PASS") {
		t.Errorf("want INCOMPLETE and no PASS:\n%s", out)
	}

	r.out.Reset()
	r.g.Config.Advisor = &fnAdvisor{fn: func(int, string) (string, error) { return "no verdict", nil }}
	if err := r.g.advise(context.Background(), in); err != nil || !strings.Contains(r.out.String(), "未完整评审") {
		t.Errorf("no verdict: err=%v\n%s", err, r.out)
	}

	// a verified BLOCK in a batch that arrived still blocks although another failed
	r.out.Reset()
	r.g.Config.Advisor = &fnAdvisor{fn: func(call int, _ string) (string, error) {
		if call == 1 {
			return `FINDING {"file":"a/big0.go","symbol":"Big0","line":3,"rule":"1","reason":"dup"}` + "\nVERDICT: BLOCK", nil
		}
		return "", errors.New("boom")
	}}
	if err := r.g.advise(context.Background(), in); err == nil {
		t.Error("verified finding must still block when other batches failed")
	}
}

// The advisor reads a change's text even when the change's own .gitattributes
// marks it as not to be diffed (D-701).
func TestShipAdvisorShowsTextWhateverAttributesSay(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/hide", "hide", map[string]string{".gitattributes": "*.go -diff\n", "a/h.go": "package a\n\nfunc HiddenMarker() {}\n"})
	r.merge(in)
	ad := &fnAdvisor{fn: func(int, string) (string, error) { return "fine\nVERDICT: PASS", nil }}
	r.g.Config.Advisor = ad
	if err := r.g.advise(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ad.all(), "+func HiddenMarker() {}") {
		t.Errorf("the advisor did not get the change:\n%s", ad.all())
	}
}
