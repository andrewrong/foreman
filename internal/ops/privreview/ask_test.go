package privreview

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
)

type fakeModel struct {
	reply string
	err   error
	got   claude.OneshotSpec
}

func (f *fakeModel) Oneshot(_ context.Context, s claude.OneshotSpec) (claude.OneshotResult, error) {
	f.got = s
	return claude.OneshotResult{Text: f.reply, CostUSD: 0.125}, f.err
}

func TestPrivacyAskAnswersBareJson(t *testing.T) {
	const bare = `{"findings":[{"block":1,"line":12,"code":"account"}]}`
	costs := filepath.Join(t.TempDir(), "costs")
	for _, reply := range []string{bare, "```json\n" + bare + "\n```", "\n" + bare + "\n"} {
		m := &fakeModel{reply: reply}
		var out bytes.Buffer
		if err := Ask(context.Background(), m, strings.NewReader("PROMPTTEXT"), &out, costs); err != nil {
			t.Fatal(err)
		}
		if out.String() != bare {
			t.Errorf("reply %q: stdout = %q", reply, out.String())
		}
		if m.got.Model != "claude-haiku-5-5" || m.got.Prompt != "PROMPTTEXT" || !m.got.NoSession {
			t.Errorf("spec = %+v", m.got)
		}
	}
	b, err := os.ReadFile(costs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "0.125") != 3 || strings.Contains(string(b), "PROMPTTEXT") || strings.Contains(string(b), "account") {
		t.Errorf("cost file = %q", b)
	}
}

func TestPrivacyAskRefusesAnythingElse(t *testing.T) {
	costs := filepath.Join(t.TempDir(), "costs")
	for _, reply := range []string{"", "no findings", `{"findings":[]} and more`, `Here: {"findings":[]}`, `{}`, `{"findings":null}`} {
		var out bytes.Buffer
		if err := Ask(context.Background(), &fakeModel{reply: reply}, strings.NewReader("p"), &out, costs); err == nil || out.Len() != 0 {
			t.Errorf("reply %q: err=%v stdout=%q", reply, err, out.String())
		}
	}
	// A call that was paid for is counted even when its answer is refused.
	if b, _ := os.ReadFile(costs); strings.Count(string(b), "0.125") != 6 {
		t.Errorf("cost file = %q", b)
	}
	var out bytes.Buffer
	if err := Ask(context.Background(), &fakeModel{err: errors.New("down")}, strings.NewReader("p"), &out, ""); err == nil || out.Len() != 0 {
		t.Errorf("a failed call: err=%v stdout=%q", err, out.String())
	}
}
