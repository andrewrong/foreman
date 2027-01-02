package shipci

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// test:ship-forge-ci-names-failures (D-737): each failed job of a run says what
// failed in it by name: tests, tests and packages over their time budget, a
// package timeout; a job that names nothing says which step failed, a log that
// cannot be fetched says so.
func TestShipForgeCiNamesFailures(t *testing.T) {
	const stamp = "2027-01-02T03:50:00.0000000Z "
	mail := "someone" + "@" + "mail-host.io"
	// The budget step of run 53243502093: repocheck's lines, as go test -v prints them.
	budget := stamp + "=== NAME  TestTestSlow\n" +
		stamp + "    testslow_test.go:125: example.com/m/internal/workspace/leaks.TestLeaksOld: 65.8s > 60s\n" +
		stamp + "--- FAIL: TestTestSlow (0.03s)\n" +
		stamp + "=== NAME  TestTestBudget\n" +
		stamp + "    testbudget_test.go:77: example.com/m/internal/cli/shipcmd: 232.6s > 180s\n" +
		stamp + "--- FAIL: TestTestBudget (0.03s)\n" +
		stamp + "FAIL\n" + stamp + "FAIL\texample.com/m/internal/repocheck\t1.2s\n"
	timeout := stamp + "panic: test timed out after 8m0s\n" + stamp + "\trunning tests:\n" +
		stamp + "\t\tTestStuck (7m59s)\n" + stamp + "\n" + stamp + "goroutine 1 [running]:\n" +
		stamp + "FAIL\texample.com/m/slow\t480.0s\n" +
		stamp + "--- FAIL: TestFor/" + mail + " (0.00s)\n"

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs/11/jobs", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"jobs":[{"id":1,"name":"rest","conclusion":"failure"},{"id":2,"name":"app","conclusion":"timed_out"},
		 {"id":3,"name":"lint","conclusion":"failure","steps":[{"name":"checkout","conclusion":"success"},{"name":"golangci-lint","conclusion":"failure"}]},
		 {"id":4,"name":"web","conclusion":"failure"},{"id":5,"name":"e2e","conclusion":"success"}]}`)
	})
	logs := map[string]string{"1": budget, "2": timeout, "3": stamp + "##[error]Process completed with exit code 1.\n"}
	mux.HandleFunc("GET /repos/o/r/actions/jobs/{job}/logs", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/blob/"+r.PathValue("job"), http.StatusFound)
	})
	mux.HandleFunc("GET /blob/{job}", func(w http.ResponseWriter, r *http.Request) {
		if body, ok := logs[r.PathValue("job")]; ok {
			fmt.Fprint(w, body)
			return
		}
		http.Error(w, "gone", http.StatusGone)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := client.New(client.Config{BaseURL: srv.URL, Token: "t", Meters: meter.NewStore(), Clock: clock.NewFake(time.Date(2027, 1, 2, 4, 0, 0, 0, time.UTC))})

	got, err := CI{Client: c, Owner: "o", Repo: "r"}.FailedTests(context.Background(), 11)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"rest: TestTestSlow",
		"rest: TestTestBudget",
		"rest: example.com/m/internal/workspace/leaks.TestLeaksOld over budget (65.8s > 60s)",
		"rest: example.com/m/internal/cli/shipcmd over budget (232.6s > 180s)",
		"rest: package example.com/m/internal/repocheck",
		"app: TestFor/[redacted:email]",
		"app: TestStuck running at the 8m0s timeout",
		"app: package example.com/m/slow",
		"lint: no failing test named (failed step: golangci-lint)",
		"web: log not fetched: github: 410 gone",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}
