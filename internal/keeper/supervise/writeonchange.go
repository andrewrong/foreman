package supervise

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

// writeJSONIfChanged publishes v as the whole of path (mode 0600, parent
// directories made) and touches the disk only when the bytes differ from the
// file now: the keeper repeats most of these records every pass, and a
// rewrite that changes nothing still costs a temp file, a rename and the
// directory updates (D-488). The file itself is the record of what was last
// written, so a file removed or edited by someone else is written again. A
// change is replaced atomically: readers in other processes see the old or the
// new file, never a part.
func writeJSONIfChanged(path string, v any) {
	raw, _ := json.Marshal(v)
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, raw) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}
