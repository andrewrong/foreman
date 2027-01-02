package ship

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// test:ship-ci-first-failure-recorded (D-737): before a failed run is rerun,
// what its first attempt named as failed is read, printed and kept in the
// record, also when the rerun passes; when it cannot be read, ship says so and
// reruns all the same.
func TestShipCiFirstFailureRecorded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		failed []string
		err    error
		said   []string
	}{
		"named":   {failed: []string{"rest: TestTestSlow", "rest: p.TestOld over budget (65.8s > 60s)"}, said: []string{"rest: TestTestSlow", "rest: p.TestOld over budget (65.8s > 60s)"}},
		"no logs": {err: errors.New("410 gone"), said: []string{"cannot read what failed in CI run 7: 410 gone"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			clk := clock.NewFake(time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC))
			run := Run{ID: 7, Name: "test", Event: "push", Status: "completed", Conclusion: "failure", Number: 3, Attempt: 1, Created: clk.Now()}
			passed := run
			passed.Conclusion, passed.Attempt = "success", 2
			ci := &fakeCI{script: [][]Run{{run}, {passed}}, failed: c.failed, failedErr: c.err}
			var out strings.Builder
			s := &Ship{Config: Config{CIPoll: time.Second, CITimeout: time.Hour}, CI: ci, Clock: clk, Out: &out}
			stop := drive(clk, time.Second)
			defer stop()
			rec := &Record{}
			if err := s.waitCI(context.Background(), "abc", clk.Now(), rec); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ci.asked, []int{0}) || len(ci.reruns) != 1 {
				t.Errorf("read after %v reruns, reruns %v; want one read before the one rerun", ci.asked, ci.reruns)
			}
			for _, w := range c.said {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output lacks %q:\n%s", w, out.String())
				}
			}
			if !slices.Equal(rec.CIFailed, c.failed) {
				t.Errorf("record %q, want %q", rec.CIFailed, c.failed)
			}
		})
	}
}
