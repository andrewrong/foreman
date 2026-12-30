package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// test:slow-test-notice-reaches-context (D-695): the slow-test notice of the
// brief is in the context.md of the coder and of the reviewer session.
func TestSlowTestNoticeReachesContext(t *testing.T) {
	t.Parallel()
	for _, role := range []string{sched.RoleCoder, sched.RoleReviewer} {
		got := Session{}.request(sched.SessionJob{Role: role, RunID: "r1", RunDir: t.TempDir(), SessionRepo: t.TempDir(),
			Brief: sched.Brief{Role: role, TestTime: "took 100s, median 40s"}})
		if !strings.Contains(got.Context, "## Test time\n\ntook 100s, median 40s\n") {
			t.Errorf("%s context.md lacks the slow-test notice:\n%s", role, got.Context)
		}
	}
}
