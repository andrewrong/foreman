package smcheck

import (
	"os"
	"path/filepath"
	"testing"
)

func readSpec(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "design", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
