package launch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:warm-up-dirs-held (D-629): while the warm-up runs, its scratch dir and a
// language's run dir in the tmp root are held, so no sweep takes them however
// long they stay quiet.
func TestWarmUpDirsHeld(t *testing.T) {
	master, src, sb, path := fillEnv(t, "#!/bin/sh\necho x > \"$FAKE_STORE/pkg\"\n")
	root := testkit.TinyDir(t)
	t.Setenv(TmpRootEnv, root)
	seen := map[shorttmp.Kind]bool{}
	sweepAll := func() []string {
		for _, pattern := range []string{"fws-*", "fw-*"} {
			dirs, _ := filepath.Glob(filepath.Join(root, pattern))
			for _, d := range dirs {
				kind, _, _ := shorttmp.Classify(filepath.Base(d))
				seen[kind] = true
			}
		}
		removed, err := shorttmp.Sweep(root, time.Time{}, func(shorttmp.Entry) shorttmp.Verdict { return shorttmp.Reap })
		if err != nil || len(removed) > 0 {
			t.Errorf("swept during the warm-up: %v, %v", removed, err)
		}
		return os.Environ()
	}
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Environ: sweepAll,
		Langs: []LangWarm{{Lang: "python", Dir: ".", Caches: map[string]string{"FAKE_STORE": "fake-store"}, Commands: [][]string{{"fakepm"}}}}})
	if err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if !seen[shorttmp.KindWarmScratch] || !seen[shorttmp.KindLangWarm] {
		t.Fatalf("dirs seen in the tmp root: %v", seen)
	}
}
