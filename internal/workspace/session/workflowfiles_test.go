package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// test:mirror-workflow-files-read (D-435): the mirror yields the workflow files
// of the default branch, and only those, without a checkout.
func TestMirrorWorkflowFilesRead(t *testing.T) {
	ctx := context.Background()
	r := newRunner(t)
	remote := seedRemote(t, r)
	work := filepath.Join(t.TempDir(), "w")
	must(r.Run(ctx, "", "clone", remote, work))
	mustErr(t, os.MkdirAll(filepath.Join(work, ".github", "workflows"), 0o755))
	for name, text := range map[string]string{".github/workflows/ci-web.yml": "name: ci-web\n", ".github/workflows/notes.md": "x", "other.yml": "y"} {
		mustErr(t, os.WriteFile(filepath.Join(work, name), []byte(text), 0o600))
	}
	must(r.Run(ctx, work, "add", "-A"))
	must(r.Run(ctx, work, "commit", "-m", "workflows"))
	must(r.Run(ctx, work, "push", "origin", "HEAD:refs/heads/main"))
	m, err := CloneMirror(ctx, r, filepath.Join(t.TempDir(), "mirror.git"), remote)
	mustErr(t, err)
	got, err := m.WorkflowFiles(ctx)
	mustErr(t, err)
	if len(got) != 1 || got[".github/workflows/ci-web.yml"] != "name: ci-web\n" {
		t.Fatalf("workflow files = %v", got)
	}
}
