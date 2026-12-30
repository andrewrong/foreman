package code

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-121: context.md names the run directory, so a session that writes its
// result file "in the run directory" knows where that is.
func TestContextNamesRunDirectory(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "scripted")
	if _, err := w.env.Prepare(context.Background(), w.request()); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(w.run, "context.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "The run directory is `"+w.run+"`") {
		t.Errorf("context.md does not name the run directory %s:\n%s", w.run, body)
	}
}
