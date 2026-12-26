package supervise

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/privguard"
)

// busySaid is how much of a failed busy_check's output is kept.
const busySaid = 300

// BusyCheck runs argv, a service's busy_check, in dir: exit 0 is idle, an exit
// code in busy is busy. Anything else is a failed check, reported with the
// redacted tail of what it printed, on one line (D-631).
func BusyCheck(ctx context.Context, argv []string, dir string, env []string, busy []int) (bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = time.Second // a child left behind may keep the output open
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return false, nil
	case errors.As(err, &ee) && slices.Contains(busy, ee.ExitCode()):
		return true, nil
	}
	said := strings.Join(strings.Fields(privguard.Redact(string(out))), " ")
	if len(said) > busySaid {
		said = "..." + said[len(said)-busySaid:]
	}
	if said == "" {
		return false, fmt.Errorf("busy_check: %w", err)
	}
	return false, fmt.Errorf("busy_check: %w: %s", err, said)
}
