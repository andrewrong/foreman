package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/report/turns"
)

// wasteStream is a synthetic session: two hunting turns (git log, a
// recursive grep), then the closing response.
const wasteStream = `{"type":"assistant","message":{"id":"m1","usage":{"cache_creation_input_tokens":30000},"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git log --oneline -30"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"abc one"}]}}
{"type":"assistant","message":{"id":"m2","usage":{"cache_creation_input_tokens":2000},"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"grep -rn Foo ."}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"a.go:1:Foo"}]}}
{"type":"assistant","message":{"id":"m3","usage":{"cache_creation_input_tokens":1000},"content":[{"type":"text","text":"done"}]}}
{"type":"result","total_cost_usd":0.4}
`

// test:digest-waste-line (D-166): the digest names yesterday's Run with most
// turns and the per-class totals, read from runs-ok/; a Run from another day
// or without a kept stream is not counted.
func TestDigestWasteLine(t *testing.T) {
	r := newDigestRig(t, "")
	yesterday := r.clk.Now().AddDate(0, 0, -1)
	streams := filepath.Join(r.home, "runs-ok")
	r.d.Waste = turns.DigestFunc(r.st.Work, streams)
	r.req("R-demo-1")
	for _, run := range []struct {
		id   string
		at   time.Time
		kept bool
	}{{"r1", yesterday.Add(time.Hour), true}, {"r2", yesterday.Add(2 * time.Hour), false}, {"r3", yesterday.Add(-48 * time.Hour), true}} {
		r.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome)
			VALUES (?, 'R-demo-1', 'coder', 'ended', 1, 'x', 1, ?, ?, 'ok')`, run.id, ts(run.at), ts(run.at.Add(time.Minute)))
		if run.kept {
			dir := filepath.Join(streams, run.id)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(wasteStream), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"昨日最多轮：r1 coder 3 轮（找上下文 2，foreman 杂事 0，环境 0）",
		"昨日各类轮数（1 个 Run）：工作 1，找上下文 2，foreman 杂事 0，环境 0；估计新写入缓存：找上下文 3k",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("digest lacks %q:\n%s", want, text)
		}
	}
}
