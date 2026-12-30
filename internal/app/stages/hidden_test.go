package stages

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// The second reviewer diff is read the same way as the packet's: a binary file
// is named with its size (D-701).
func TestWorkspaceDiffNamesBinaryFiles(t *testing.T) {
	t.Parallel()
	got := packetWorkspace(t, "blob.bin", "a\x00b").Diff(context.Background(), sched.DiffSpec{StepID: "R-p-1/S1", Branch: "foreman/R-p-1"})
	if !strings.Contains(got, "blob.bin") || !strings.Contains(got, "3 bytes") {
		t.Errorf("diff = %q", got)
	}
}
