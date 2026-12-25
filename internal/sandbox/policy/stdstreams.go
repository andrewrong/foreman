package policy

import (
	"path/filepath"
	"runtime"
)

// diffTemp is the temp file macOS diff makes, at a fixed place whatever
// TMPDIR says, to hold a stdin that is not a regular file (`... | diff -`,
// `diff /dev/stdin`): mkstemp on /tmp/diff.XXXXXXXX (D-621). srt matches real
// paths, so /tmp is resolved; "" when it cannot be.
func diffTemp() string {
	tmp, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		return ""
	}
	return filepath.Join(tmp, "diff.????????")
}

// ownStreams are the srt filesystem entries that let a session use its own
// standard streams on macOS (D-621). A shell redirect to /dev/stdout or
// /dev/stderr opens the process's own /dev/fd entry, which srt's literal
// /dev/stdout does not cover when the stream is a pipe; /dev/fd/N only ever
// names the opener's own descriptors. diff's temp file is opened by name only,
// so the rest of the system temp directory stays denied (D-090 ⑥).
func ownStreams() (read, write []string) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	d := nonEmpty(diffTemp())
	return d, append([]string{"/dev/fd"}, d...)
}
