package leaks

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
)

// DropCallersZones starts the program again without ZONEINFO and GOROOT when it
// was given either: the time package would read zones from there, and privguard
// lets the words of a zone name pass (D-723). Unsetting them is not enough,
// since runtime.GOROOT keeps the value the process started with. It returns
// only when there is nothing to drop, or on an error.
func DropCallersZones() error {
	env := os.Environ()
	clean := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, "ZONEINFO=") || strings.HasPrefix(kv, "GOROOT=")
	})
	if len(clean) == len(env) {
		return nil
	}
	self, err := os.Executable()
	if err == nil {
		err = syscall.Exec(self, os.Args, clean)
	}
	return fmt.Errorf("start again without ZONEINFO and GOROOT: %w", err)
}
