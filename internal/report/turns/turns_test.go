package turns

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// fixture builds a synthetic stream-json session in the shape Claude Code
// writes: one assistant event per content block (same message id and usage),
// one user event per tool result, and a final result event.
type fixture struct {
	lines []string
	n     int
}

func (f *fixture) emit(v any) {
	b, _ := json.Marshal(v)
	f.lines = append(f.lines, string(b))
}

// turn adds one response with the given cache write; calls are
// {tool, input, result, failed}.
func (f *fixture) turn(cacheWrite int64, calls ...fcall) {
	f.n++
	id := fmt.Sprintf("msg_%d", f.n)
	usage := map[string]any{"input_tokens": 2, "cache_creation_input_tokens": cacheWrite, "output_tokens": 5}
	msg := func(block any) map[string]any {
		return map[string]any{"type": "assistant", "message": map[string]any{"id": id, "usage": usage, "content": []any{block}}}
	}
	if len(calls) == 0 {
		f.emit(msg(map[string]any{"type": "text", "text": "done"}))
		return
	}
	f.emit(msg(map[string]any{"type": "text", "text": "thinking"}))
	for i, c := range calls {
		tid := fmt.Sprintf("tu_%d_%d", f.n, i)
		f.emit(msg(map[string]any{"type": "tool_use", "id": tid, "name": c.tool, "input": c.input}))
	}
	for i, c := range calls {
		tid := fmt.Sprintf("tu_%d_%d", f.n, i)
		f.emit(map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": tid, "is_error": c.failed, "content": c.result}}}})
	}
}

type fcall struct {
	tool   string
	input  map[string]any
	result string
	failed bool
}

func bash(cmd, result string) fcall {
	return fcall{tool: "Bash", input: map[string]any{"command": cmd}, result: result}
}

func (f *fixture) stream() *strings.Reader {
	f.emit(map[string]any{"type": "result", "total_cost_usd": 0.5})
	return strings.NewReader("not json\n" + strings.Join(f.lines, "\n") + "\n")
}

const reviewContext = "## Changed files\n internal/pages/tiers.go | 12 +\n web/src/candidates.ts | 4 +\n"

// reviewRun is the shape of a real 14-turn integrate review: the diff base is
// re-derived, the PR body is checked against CI, the verdict is written, then
// the result check is fought.
func reviewRun() *fixture {
	f := &fixture{}
	f.turn(45000, bash("git diff --stat main...HEAD | tail -30 && git diff main...HEAD --name-only", strings.Repeat("x", 800)))
	f.turn(4000, bash("git branch -a | head; B=$(git merge-base HEAD abc^2); git diff $B HEAD", strings.Repeat("x", 1100)))
	f.turn(5600, bash("git grep -l -e short_put_tiers -- ':!docs/**' | head -30", strings.Repeat("x", 1200)))
	f.turn(5500, bash("grep -n -e short_put_tiers cmd/ot/check_blocks.go web/src/pages/other.ts", strings.Repeat("x", 400)))
	f.turn(2000, bash("cd /srv/p && grep -rn body_must_match --include=*.toml .", "x"))
	f.turn(700, bash("grep -n -B2 -A12 pull_request.body .github/workflows/checks.yml | head -60", "x"))
	f.turn(300, bash("grep -rn 'PR_BODY\\|Contracts:' scripts/contracts/*.go | head -20", strings.Repeat("x", 90)))
	f.turn(600, bash("sed -n 130,240p scripts/contracts/main.go", strings.Repeat("x", 380)))
	f.turn(1800, bash("grep -n -A25 '^func contractOf' scripts/contracts/main.go; git log --all", strings.Repeat("x", 100)))
	f.turn(800, fcall{tool: "Write", input: map[string]any{"file_path": "/h/runs/re9/result.json", "content": "{}"}, result: "ok"})
	f.turn(700, fcall{tool: "Bash", input: map[string]any{"command": "$FOREMAN_RESULT_CHECK"}, result: "command not found", failed: true})
	f.turn(150, bash("eval \"$FOREMAN_RESULT_CHECK\"; echo exit=$?", "exit=0"))
	f.turn(750, bash("cd /h/runs/re9 && python3 -I -c \"import json;d=json.load(open('result.json'));d['note']=d['note'][:500]\"", "ok"))
	f.turn(750)
	return f
}

// test:turns-classify-review-run-waste (D-166): the 14 turns of the case
// study are labelled work 2, context 4, foreman housekeeping 8.
func TestTurnsClassifyReviewRunWaste(t *testing.T) {
	rep, err := Analyze(reviewRun().stream(), Options{Context: reviewContext, StrictReads: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Turns != 14 {
		t.Fatalf("turns = %d, want 14", rep.Turns)
	}
	got := map[Class]int{}
	for c, s := range rep.Stats {
		got[c] = s.Turns
	}
	want := map[Class]int{Work: 2, Context: 4, Meta: 8}
	for _, c := range Classes() {
		if got[c] != want[c] {
			t.Errorf("%s turns = %d, want %d (all: %v)", c, got[c], want[c], got)
		}
	}
	if rep.CostUSD != 0.5 {
		t.Errorf("cost = %v, want the result event's 0.5", rep.CostUSD)
	}
	// Without context.md nothing says the unnamed files were outside the diff.
	rep, _ = Analyze(reviewRun().stream(), Options{StrictReads: true})
	if rep.Stats[Context].Turns != 3 {
		t.Errorf("without context.md the plain grep of files is work: context turns = %d, want 3", rep.Stats[Context].Turns)
	}
}

// test:turns-cache-write-attribution (D-166): the cache write of a response
// belongs to the calls of the one before it, split by result size; the first
// response's write is the base.
func TestTurnsCacheWriteAttribution(t *testing.T) {
	f := &fixture{}
	f.turn(40000, bash("git log --oneline -20", strings.Repeat("x", 300)), bash("go test ./...", strings.Repeat("x", 99))) // result sizes 300 and 99
	f.turn(4000, bash("which uv", "x"))
	f.turn(500)
	rep, err := Analyze(f.stream(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Base != 40000 || rep.CacheWrite != 44500 {
		t.Errorf("base %d total %d, want 40000 and 44500", rep.Base, rep.CacheWrite)
	}
	// 4000 split 301:100 -> 3002 and 997; the remainder (1) goes to the first call.
	if got := rep.Stats[Context].CacheWrite; got != 3003 {
		t.Errorf("context write = %d, want 3003", got)
	}
	if got := rep.Stats[Work].CacheWrite; got != 997 {
		t.Errorf("work write = %d, want 997", got)
	}
	if got := rep.Stats[Env].CacheWrite; got != 500 {
		t.Errorf("env write = %d, want 500 (the closing response follows the which call)", got)
	}
	var sum int64
	for _, s := range rep.Stats {
		sum += s.CacheWrite
	}
	if sum+rep.Base != rep.CacheWrite {
		t.Errorf("classes %d + base %d != total %d", sum, rep.Base, rep.CacheWrite)
	}
}

// test:turns-classify-rules-table (D-166): the rule table on single calls.
func TestTurnsClassifyRulesTable(t *testing.T) {
	read := func(p string) fcall { return fcall{tool: "Read", input: map[string]any{"file_path": p}} }
	edit := func(p string) fcall { return fcall{tool: "Edit", input: map[string]any{"file_path": p}} }
	cases := []struct {
		name string
		call fcall
		want Class
	}{
		{"go test", bash("go test ./internal/pages/...", ""), Work},
		{"cd then go test", bash("cd /w && go test ./...", ""), Work},
		{"npm test", bash("npm test", ""), Work},
		{"uv run pytest", bash("uv run pytest -q", ""), Work},
		{"git diff on refs", bash("git diff main...HEAD", ""), Context},
		{"git log", bash("git log --oneline", ""), Context},
		{"git merge-base", bash("git merge-base HEAD main", ""), Context},
		{"git show", bash("git show abc123:path/f.go", ""), Context},
		{"recursive grep", bash("grep -rn short_put .", ""), Context},
		{"find", bash("find . -name '*.go'", ""), Context},
		{"rg", bash("rg tiers", ""), Context},
		{"commit is work", bash("git commit -m x", ""), Work},
		{"cat file named in context", bash("cat internal/pages/tiers.go", ""), Work},
		{"cat file outside context", bash("cat internal/other/x.go", ""), Context},
		{"read named file by absolute path", read("/w/sessions/R-1/internal/pages/tiers.go"), Work},
		{"read outside context", read("/w/sessions/R-1/internal/other/x.go"), Context},
		{"Glob", fcall{tool: "Glob", input: map[string]any{"pattern": "**/*.go"}}, Context},
		{"Grep over the repo", fcall{tool: "Grep", input: map[string]any{"pattern": "x"}}, Context},
		{"edit", edit("/w/internal/other/x.go"), Work},
		{"CI workflow read", read("/w/.github/workflows/ci.yml"), Meta},
		{"PR body rule grep", bash("grep -rn body_must_match config", ""), Meta},
		{"result check", bash("$FOREMAN_RESULT_CHECK", ""), Meta},
		{"result.json edit", edit("/h/runs/r1/result.json"), Meta},
		{"which", bash("which uv", ""), Env},
		{"version", bash("node --version", ""), Env},
		{"pnpm install", bash("pnpm install --frozen-lockfile", ""), Env},
		{"uv sync", bash("uv sync", ""), Env},
		{"curl", bash("curl -s https://example.org", ""), Env},
		{"go mod download", bash("go mod download", ""), Env},
		{"WebFetch", fcall{tool: "WebFetch", input: map[string]any{"url": "https://example.org"}}, Env},
	}
	for _, c := range cases {
		f := &fixture{}
		f.turn(100, c.call)
		f.turn(100)
		rep, err := Analyze(f.stream(), Options{Context: reviewContext, StrictReads: true})
		if err != nil {
			t.Fatal(err)
		}
		wantTurns := 1 // the call's turn; the closing response is work
		if c.want == Work {
			wantTurns = 2
		}
		if rep.Stats[c.want].Turns != wantTurns {
			t.Errorf("%s: want %d %s turns, got %v", c.name, wantTurns, c.want, rep.Stats)
		}
	}
}

// test:turns-retry-and-sandbox-are-meta (D-166): repeating a failed command
// with no edit in between, and a refusal by the sandbox, are housekeeping; a
// test re-run after an edit is work.
func TestTurnsRetryAndSandboxAreMeta(t *testing.T) {
	fail := func(cmd string) fcall {
		return fcall{tool: "Bash", input: map[string]any{"command": cmd}, result: "FAIL", failed: true}
	}
	f := &fixture{}
	f.turn(100, fail("go test ./a"))
	f.turn(100, fcall{tool: "Edit", input: map[string]any{"file_path": "/w/a.go"}, result: "ok"})
	f.turn(100, fail("go test ./a")) // after an edit: work again
	f.turn(100, fail("go test ./a")) // no edit since the last failure: a retry
	f.turn(100, fcall{tool: "Bash", input: map[string]any{"command": "touch /etc/x"}, result: "touch: Operation not permitted", failed: true})
	f.turn(100)
	rep, err := Analyze(f.stream(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Stats[Meta].Turns != 2 || rep.Stats[Work].Turns != 4 {
		t.Errorf("meta %d work %d, want 2 and 4: %v", rep.Stats[Meta].Turns, rep.Stats[Work].Turns, rep.Stats)
	}
}

// test:turns-report-renders (D-166): the table lists the five Runs with most
// turns and totals per role and class; the digest lines name the worst Run.
func TestTurnsReportRenders(t *testing.T) {
	rows := []Row{{ID: "re9", Req: "R-demo-23", Role: "reviewer", Report: analyze(t, reviewRun(), Options{Context: reviewContext, StrictReads: true})}}
	for i := range 6 {
		f := &fixture{}
		f.turn(1000, bash("go test ./...", "ok"))
		f.turn(1000)
		rows = append(rows, Row{ID: fmt.Sprintf("rc%d", i), Req: "R-demo-1", Role: "coder", Report: analyze(t, f, Options{})})
	}
	table := Table(rows, 2, "48 小时")
	for _, want := range []string{"7 个 Run 有保留的事件流，2 个没有", "re9", "reviewer", "coder", "按角色合计", "按类合计", "找上下文", "首轮上下文"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}
	if n := strings.Count(table, "\nrc"); n != 4 {
		t.Errorf("table lists %d coder runs in the top 5 next to re9, want 4:\n%s", n, table)
	}
	line := DigestText(rows)
	if !strings.Contains(line, "昨日最多轮：re9 reviewer 14 轮（找上下文 4，foreman 杂事 8，环境 0）") {
		t.Errorf("digest text:\n%s", line)
	}
	if !strings.Contains(line, "昨日各类轮数（7 个 Run）：工作 14，找上下文 4，foreman 杂事 8，环境 0") {
		t.Errorf("digest totals:\n%s", line)
	}
	if DigestText(nil) != "" {
		t.Error("no runs must add nothing to the digest")
	}
}

func analyze(t *testing.T, f *fixture, opt Options) *Report {
	t.Helper()
	rep, err := Analyze(f.stream(), opt)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}
