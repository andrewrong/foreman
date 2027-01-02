package context

import (
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-732: the check_fail of a failed command names the tests its output names,
// beside the log tail the coder reads.
func TestOutputFailNamesTheTests(t *testing.T) {
	t.Parallel()
	ev := OutputFail("abc", "=== RUN   TestSum\n--- FAIL: TestSum (0.00s)\nFAIL\n", "tail")
	if ev.Name != model.EventCheckFail || ev.Head != "abc" || ev.LogTail != "tail" || !slices.Equal(ev.FailingTests, []string{"TestSum"}) {
		t.Errorf("event = %+v", ev)
	}
}
