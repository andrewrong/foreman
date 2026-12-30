package git

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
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
	// Major.minor alone: distributions add parts semver rejects (2.41.0.windows.1).
	nums := strings.SplitN(f[2]+"..", ".", 3)
	v := "v" + nums[0] + "." + nums[1]
	if !semver.IsValid(v) {
		return "", false, fmt.Errorf("git: %s: version %q", bin, f[2])
	}
	return f[2], semver.Compare(v, "v"+MinVersion) >= 0, nil
}
