package live

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPipedDiffAndStdStreamsUnderRealSrt (D-621): an acceptance command that
// pipes into `diff -` passes in the real srt sandbox. macOS diff copies a
// stdin that is not a regular file to a fixed /tmp/diff.XXXXXXXX (TMPDIR is
// ignored), and a shell redirect to /dev/stdout or /dev/stderr opens the
// process's own /dev/fd entry; both were refused with "Operation not
// permitted". The rest of the system temp directory stays unreadable.
func TestPipedDiffAndStdStreamsUnderRealSrt(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	home := liveHome(t, "fmsd")
	repo, run := filepath.Join(home, "repo"), filepath.Join(home, "run")
	for _, d := range []string{repo, run, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "compose.yaml"), []byte("image: KEEPER_IMAGE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The shape of the R-math-trainer-12 acceptance item.
	script := `cd ` + repo + ` || exit 9
printf 'image: CREW_IMAGE\n' > "$TMPDIR/compose.base" && sed 's/CREW_/KEEPER_/g' "$TMPDIR/compose.base" | diff - compose.yaml; echo "pipe-diff=$?"
printf 'image: KEEPER_IMAGE\n' | diff /dev/stdin compose.yaml; echo "stdin-diff=$?"
echo to-stdout >/dev/stdout; echo "stdout=$?"
echo to-stderr >/dev/stderr; echo "stderr=$?"
ls /tmp/ >/dev/null 2>&1; echo "list-tmp=$?"`
	code, out := liveRun(t, srt, node, "/usr/bin:/bin", nil, repo, run, []string{"/bin/sh", "-c", script})
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{"pipe-diff=0", "stdin-diff=0", "to-stdout\nstdout=0", "to-stderr\nstderr=0", "list-tmp=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in the sandboxed output:\n%s", want, out)
		}
	}
}
