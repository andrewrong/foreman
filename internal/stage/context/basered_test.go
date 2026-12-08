package context

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

func baseRedOps(t *testing.T, checks string, logs map[int64]string) *ops.Ops {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/rate_limit":
			_, _ = w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":5000,"reset":1800003600}}}`))
		case strings.HasSuffix(r.URL.Path, "/commits/s1/check-runs"):
			_, _ = w.Write([]byte(checks))
		case strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/actions/jobs/") && strings.HasSuffix(r.URL.Path, "/logs"):
			var id int64
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/repos/acme/widgets/actions/jobs/"), "%d", &id)
			if _, ok := logs[id]; !ok {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("/blob/%d", id), http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/blob/"):
			var id int64
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/blob/"), "%d", &id)
			_, _ = w.Write([]byte(logs[id]))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	m := meter.NewStore()
	g := gate.New(gate.Options{Clock: clk, Config: meter.DefaultConfig(), Meters: m, Ledger: ledger.New()})
	o := ops.New(ops.Config{Client: client.New(client.Config{BaseURL: srv.URL, Token: "tok", Meters: m, Clock: clk}), Gate: g, Meters: m, Clock: clk})
	if err := o.EnsureFresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return o
}

// RES-BASE: the requirement made for a red base carries what failed: the failing
// workflows, the failing jobs and a bounded, cleaned and redacted log excerpt.
func TestBaseFailureReportCarriesJobsAndLog(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 400; i++ {
		b.WriteString("2026-05-01T10:00:00.1234567Z noise " + strings.Repeat("x", 60) + "\n")
	}
	b.WriteString("2026-05-01T10:00:01Z --- FAIL: TestCart (0.00s)\n")
	b.WriteString("2026-05-01T10:00:01Z     cart_test.go:42: got 2 want 3 for zed" + "@corp." + "io\n")
	checks := `{"check_runs":[
	 {"id":7,"name":"go test (ubuntu)","status":"completed","conclusion":"failure","head_sha":"s1","check_suite":{"id":1}},
	 {"id":8,"name":"lint","status":"completed","conclusion":"success","head_sha":"s1","check_suite":{"id":2}},
	 {"id":9,"name":"vet","status":"completed","conclusion":"failure","head_sha":"s1","check_suite":{"id":1}}]}`
	o := baseRedOps(t, checks, map[int64]string{7: b.String()}) // job 9 has no readable log
	red := ops.BaseRed{SHA: "s1", Runs: []ops.Run{{ID: 12, Name: "ci-go", Conclusion: "failure", HeadSHA: "s1"}}}
	got := BaseFailureReport(context.Background(), o, ops.Repo{Owner: "acme", Name: "widgets"}, ops.Call{}, red)
	if len(got.Workflows) != 1 || got.Workflows[0] != "ci-go" {
		t.Fatalf("workflows = %v", got.Workflows)
	}
	if strings.Join(got.Jobs, ",") != "go test (ubuntu),vet" {
		t.Fatalf("jobs = %v", got.Jobs)
	}
	for _, want := range []string{"== go test (ubuntu)", "--- FAIL: TestCart", "got 2 want 3", "[redacted:email]"} {
		if !strings.Contains(got.LogTail, want) {
			t.Errorf("log tail lacks %q:\n%s", want, got.LogTail)
		}
	}
	for _, bad := range []string{"2026-05-01T", "corp." + "io"} {
		if strings.Contains(got.LogTail, bad) {
			t.Errorf("log tail must not contain %q", bad)
		}
	}
	if strings.Count(got.LogTail, "noise") > 1 { // only the line before the marker is kept
		t.Errorf("log tail keeps the noise lines")
	}
	if n := strings.Count(got.LogTail, "\n") + 1; n > maxTailLines || len(got.LogTail) > maxTailChars {
		t.Errorf("log tail has %d lines, %d chars", n, len(got.LogTail))
	}
}
