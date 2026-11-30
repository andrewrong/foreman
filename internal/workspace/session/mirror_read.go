package session

import (
	"context"
	"fmt"
	"strings"
)

// Reading the default branch of the mirror without a checkout (onboarding,
// D-135): its head, its tracked files and one blob.

// DefaultHead is the commit of the mirror's default branch.
func (m *Mirror) DefaultHead(ctx context.Context) (string, error) {
	branch, err := m.DefaultBranch(ctx)
	if err != nil {
		return "", err
	}
	return m.BranchSHA(ctx, branch)
}

// TreeFiles lists the files of commit sha (slash-separated, repository-relative).
func (m *Mirror) TreeFiles(ctx context.Context, sha string) ([]string, error) {
	out, err := m.r.Run(ctx, m.Dir, "ls-tree", "-r", "--name-only", "-z", "--end-of-options", sha)
	if err != nil {
		return nil, fmt.Errorf("session: list files of %.8s: %w", sha, err)
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// Blob returns the content of path at commit sha.
func (m *Mirror) Blob(ctx context.Context, sha, path string) (string, error) {
	return m.r.Run(ctx, m.Dir, "cat-file", "blob", sha+":"+path)
}
