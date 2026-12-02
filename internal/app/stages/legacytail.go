package stages

import (
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// modernConflictTail rewrites a failure log that an earlier foreman stored for
// a conflict with the default branch. That text told the coder to rebase onto
// the requirement branch's own tip, which changes nothing (D-197); a fix step
// that was queued before the change and is resumed would otherwise show it
// again. Any other log is returned as it is. The rewrite only needs the file
// list, which the old text carries on its "Conflicting files:" line.
func modernConflictTail(tail string) string {
	const oldRun = "Run: git rebase refs/foreman/base"
	const filesLine = "Conflicting files: "
	if !strings.Contains(tail, oldRun) || !strings.Contains(tail, "default branch") {
		return tail
	}
	for _, line := range strings.Split(tail, "\n") {
		if files, ok := strings.CutPrefix(line, filesLine); ok && strings.TrimSpace(files) != "" {
			return integrate.DefaultConflictTail(strings.Split(files, ", "))
		}
	}
	return tail
}
