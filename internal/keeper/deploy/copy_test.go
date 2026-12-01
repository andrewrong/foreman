package deploy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// A release copied by keeper is started right away. Other goroutines fork
// meanwhile (git, probes), and a child must not inherit the write descriptor
// of the copy: exec would then fail with "text file busy" (golang/go#22315).
// Linux refuses such an exec; other systems may not.
func TestCopyTreeResultStartsWhileOthersFork(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "app"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("true").Run()
				}
			}
		})
	}
	defer wg.Wait()
	defer close(stop)
	for i := range 60 {
		dst := filepath.Join(base, fmt.Sprint(i))
		if err := copyTree(src, dst); err != nil {
			t.Fatal(err)
		}
		if err := exec.Command(filepath.Join(dst, "app")).Run(); err != nil {
			t.Fatalf("copy %d: %v", i, err)
		}
	}
}
