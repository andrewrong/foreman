package tools

import (
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
)

// D-508: on a CPU-starved CI shard the browser's start-up (a race for CPU
// between its processes) outran the 20 s budget. The browser is started with
// the fewest processes the page needs: GPU work in the browser process, no
// software rasterizer, and without the sandbox no zygote to feed it.
func TestProdShotStartsLeanBrowser(t *testing.T) {
	for _, tc := range []struct {
		name         string
		refused      bool
		wantNoZygote bool
	}{
		{"sandboxed start keeps the zygote", false, false},
		{"no-sandbox start drops the zygote", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, runs := fakeBrowser(t, "FATAL: whatever")
			w, _ := shotWorld(t, "http://127.0.0.1:8123")
			w.b.Shot, w.b.BrowserPath, w.b.Clock = nil, fake, clock.Real()
			w.b.UserNSRefused = func() bool { return tc.refused }
			_, _ = w.do(Request{Project: "demo", Tool: "shot", Target: "web", As: "ann"})
			data, _ := os.ReadFile(runs)
			argv := strings.SplitN(string(data), "\n", 2)[0]
			for _, want := range []string{"--in-process-gpu", "--disable-software-rasterizer"} {
				if !strings.Contains(argv, want) {
					t.Errorf("browser argv lacks %s: %s", want, argv)
				}
			}
			if got := strings.Contains(argv, "--no-zygote"); got != tc.wantNoZygote {
				t.Errorf("--no-zygote present=%v, want %v: %s", got, tc.wantNoZygote, argv)
			}
		})
	}
}
