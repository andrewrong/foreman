package shipci

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// test:ship-forge-ci-says-why-a-test-failed (D-722): under a failed test's line
// come its own message lines, a few and masked, wherever go test printed them.
func TestShipForgeCiSaysWhyATestFailed(t *testing.T) {
	mail := "someone" + "@" + "mail-host.io"
	var long strings.Builder
	for i := range 30 {
		fmt.Fprintf(&long, "        detail %d\n", i)
	}
	f := newGithubFake(t)
	// The first test is the log of run 53020045029.
	f.log = `2026-12-31T18:52:52.9899296Z === CONT  TestTestSlow
2026-12-31T18:52:52.9899552Z === CONT  TestTestBudget
2026-12-31T18:52:52.9899700Z     testbudget_test.go:70: only a note
2026-12-31T18:52:52.9899826Z --- PASS: TestTestBudget (0.03s)
2026-12-31T18:52:52.9900286Z === NAME  TestTestSlow
2026-12-31T18:52:52.9901709Z     testslow_test.go:125: e2e/quota.TestBlueprintCiQuotaWaitsAndResumes: 75.6s > 60s
2026-12-31T18:52:52.9903082Z --- FAIL: TestTestSlow (0.03s)
2026-12-31T18:52:52.9903679Z FAIL
` + "--- FAIL: TestQuiet (0.01s)\n    quiet_test.go:5: got an error for " + mail + "\n" + long.String() +
		"=== RUN   TestSub/one\n    sub_test.go:9: want 2\n=== RUN   TestSub/two\n    sub_test.go:9: fine\n" +
		"--- FAIL: TestSub (0.00s)\n    --- FAIL: TestSub/one (0.00s)\n    --- PASS: TestSub/two (0.00s)\nFAIL\tfoo\t0.1s\n"
	c := client.New(client.Config{BaseURL: f.srv.URL, Token: "t", Meters: meter.NewStore(), Clock: clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))})
	got, err := CI{Client: c, Owner: "o", Repo: "r"}.FailedLogs(context.Background(), 11)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"job go test failed:",
		"  2026-12-31T18:52:52.9903082Z --- FAIL: TestTestSlow (0.03s)",
		"      testslow_test.go:125: e2e/quota.TestBlueprintCiQuotaWaitsAndResumes: 75.6s > 60s",
		"  --- FAIL: TestQuiet (0.01s)",
		"      quiet_test.go:5: got an error for [redacted:email]"}
	for i := range 9 {
		want = append(want, fmt.Sprintf("          detail %d", i))
	}
	want = append(want, "  --- FAIL: TestSub (0.00s)", "      --- FAIL: TestSub/one (0.00s)", "      sub_test.go:9: want 2", "  FAIL\tfoo\t0.1s")
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
