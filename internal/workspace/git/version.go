package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// MinVersion is the oldest git that has --attr-source (SeeAll, D-701).
const MinVersion = "2.41"

// Bin is the git binary this runner starts.
func (r *Runner) Bin() string { return r.cfg.GitBin }

// Version asks the git binary bin for its version and reports whether it is at
// least MinVersion.
func Version(ctx context.Context, bin string) (version string, ok bool, err error) {
	res, err := OSExec(ctx, Command{Path: bin, Args: []string{"--version"}, Env: []string{"LANG=C"}})
	if err != nil {
		return "", false, err
	}
	// "git version 2.50.1 (Apple Git-155)"
	f := strings.Fields(string(res.Stdout))
	if res.ExitCode != 0 || len(f) < 3 {
		return "", false, fmt.Errorf("git: %s --version: exit %d: %q", bin, res.ExitCode, res.Stdout)
	}
	nums := strings.Split(f[2], ".")
	if len(nums) < 2 {
		return "", false, fmt.Errorf("git: %s: version %q", bin, f[2])
	}
	major, err1 := strconv.Atoi(nums[0])
	minor, err2 := strconv.Atoi(nums[1])
	if err1 != nil || err2 != nil {
		return "", false, fmt.Errorf("git: %s: version %q", bin, f[2])
	}
	return f[2], major > 2 || major == 2 && minor >= 41, nil
}
