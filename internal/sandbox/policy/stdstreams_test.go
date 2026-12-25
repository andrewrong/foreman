package policy

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// test:settings-allow-own-std-streams-and-diff-temp (D-621): on macOS the srt
// settings let a session open its own descriptors under /dev/fd (a redirect to
// /dev/stdout resolves there) and read and write the fixed-name temp file
// /tmp/diff.XXXXXXXX that diff makes for a piped stdin; the system temp
// directory itself stays denied for reading. Elsewhere nothing is added.
func TestSettingsAllowOwnStdStreamsAndDiffTemp(t *testing.T) {
	f := newFixture(t)
	js, err := mustNew(t, f.in).SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Filesystem struct {
			DenyRead   []string `json:"denyRead"`
			AllowRead  []string `json:"allowRead"`
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(js, &s); err != nil {
		t.Fatal(err)
	}
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Skip("no /tmp")
	}
	wantTemp := filepath.Join(tmp, "diff.????????")
	darwin := runtime.GOOS == "darwin"
	if got := slices.Contains(s.Filesystem.AllowWrite, "/dev/fd"); got != darwin {
		t.Errorf("allowWrite has /dev/fd = %v, want %v: %v", got, darwin, s.Filesystem.AllowWrite)
	}
	for name, list := range map[string][]string{"allowRead": s.Filesystem.AllowRead, "allowWrite": s.Filesystem.AllowWrite} {
		if got := slices.Contains(list, wantTemp); got != darwin {
			t.Errorf("%s has %s = %v, want %v: %v", name, wantTemp, got, darwin, list)
		}
	}
	if darwin && !slices.Contains(s.Filesystem.DenyRead, tmp) {
		t.Errorf("denyRead lost %s: %v", tmp, s.Filesystem.DenyRead)
	}
}
