package toolwire

import (
	"context"
	"slices"

	"github.com/andrewrong/foreman/internal/workspace/session"
)

// ReadMise is mise.toml at the head of the mirror's target branch; ok is false
// when the branch has none (not an error).
func ReadMise(ctx context.Context, m *session.Mirror) ([]byte, bool, error) {
	sha, err := m.DefaultHead(ctx)
	if err != nil {
		return nil, false, err
	}
	files, err := m.TreeFiles(ctx, sha)
	if err != nil {
		return nil, false, err
	}
	if !slices.Contains(files, "mise.toml") {
		return nil, false, nil
	}
	s, err := m.Blob(ctx, sha, "mise.toml")
	return []byte(s), err == nil, err
}
