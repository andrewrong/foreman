package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// ToolchainFailure is the failing test name of a check_fail whose cause is
// the step's own edit of the mise config (D-183).
const ToolchainFailure = "toolchain"

const maxToolchainErrBytes = 1500

// boundedErr is the redacted, bounded text of a toolchain error, kept where
// the development session can read it (D-183).
func boundedErr(err error) string {
	s := strings.ToValidUTF8(privguard.Redact(err.Error()), "�")
	if len(s) > maxToolchainErrBytes {
		cut := maxToolchainErrBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) { // never split a multi-byte character
			cut--
		}
		s = s[:cut] + " ... (cut)"
	}
	return s
}

// ownToolchainFailure turns a toolchain error of the L0 sandbox into check_fail
// when the step's own change caused it (D-183): the head differs from base in a
// mise config file foreman's resolution reads, and the base itself resolves.
// Anything else (no touched config, a base that does not resolve either, an
// ended context) is not the step's doing and keeps its error.
func ownToolchainFailure(ctx context.Context, env Env, r Request, head, base string, cause error) (model.Event, bool) {
	if !launch.IsToolchainError(cause) || ctx.Err() != nil || env.Toolchain == nil {
		return model.Event{}, false
	}
	files, err := env.Integ.PRFiles(ctx, head)
	if err != nil {
		return model.Event{}, false
	}
	var touched []string
	for _, f := range files {
		if slices.Contains(launch.MiseProjectFiles(), f) {
			touched = append(touched, f)
		}
	}
	if len(touched) == 0 {
		return model.Event{}, false
	}
	if _, err := BaseToolchain(ctx, env.Toolchain, env.Integ, base, filepath.Join(r.RunDir, "toolchain-base")); err != nil {
		return model.Event{}, false
	}
	return model.Event{Name: model.EventCheckFail, FailingTests: []string{ToolchainFailure}, LogTail: toolchainFinding(touched, cause)}, true
}

// toolchainFinding is the finding text the coder reads. Its first line is the
// stable reason the repeat guard (D-138) compares.
func toolchainFinding(touched []string, cause error) string {
	return fmt.Sprintf(`toolchain: the sandbox cannot resolve the toolchain declared by this change
Error: %s
Your change touches %s, and the base branch resolves without it.
foremand does not install tools: declare only tools that are already installed on this machine, with the version that is installed. Fix or revert the declaration.
If the requirement itself demands exactly this declaration, do not retry: report access_request in result.json so the owner can install the tool.
`, boundedErr(cause), strings.Join(touched, ", "))
}

// BaseToolchain resolves the toolchain of the commit base: the commit is
// exported to scratch (removed again) and src resolves it there. It is what a
// coder Run starts on when the session's own mise config is the broken part,
// so it grants exactly what the base config already grants (D-183).
func BaseToolchain(ctx context.Context, src launch.ToolchainSource, integ *integrate.Dir, base, scratch string) (launch.Toolchain, error) {
	if err := os.RemoveAll(scratch); err != nil {
		return launch.Toolchain{}, err
	}
	defer os.RemoveAll(scratch)
	if err := integ.ExportCheckout(ctx, base, scratch); err != nil {
		return launch.Toolchain{}, fmt.Errorf("check: export base for toolchain: %w", err)
	}
	return src.Toolchain(ctx, scratch)
}

// DefaultTip is the tip of the default branch in the mirror: the base a step's
// toolchain falls back to before any head of the step exists in the
// integration directory.
func DefaultTip(ctx context.Context, integ *integrate.Dir) (string, error) {
	return integ.MergeBase(ctx, "refs/remotes/mirror/"+integ.Default)
}
