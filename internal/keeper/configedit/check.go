package configedit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

// CheckServicesBin returns the Keeper.CheckServices hook: it writes the
// candidate to a temp file and runs `bin config check --services <file>`, so
// the binary running now judges it with its own schema (D-377).
func CheckServicesBin(home, bin string) func(ctx context.Context, candidate []byte) error {
	return func(ctx context.Context, candidate []byte) error {
		f, err := os.CreateTemp("", "foreman-services-*.toml")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, werr := f.Write(candidate)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return werr
		}
		cmd := exec.CommandContext(ctx, bin, "config", "check", "--services", f.Name())
		cmd.Env = append(os.Environ(), "FOREMAN_HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("config check: %w: %s", err, tailOf(string(out), 300))
		}
		return nil
	}
}

func tailOf(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
