package toolmise

import (
	"fmt"
	"slices"
	"time"
)

// Status is what the daemon's status line shows about the watch.
type Status struct {
	CheckedAt time.Time // the last complete check; zero before the first
	Failing   []string  // "tool version: error", tools sorted
}

// Status reads the state file; it never blocks on a running check.
func (w *Watcher) Status() Status {
	st := loadState(w.c.StatePath)
	out := Status{CheckedAt: st.CheckedAt}
	tools := make([]string, 0, len(st.Fails))
	for tool := range st.Fails {
		tools = append(tools, tool)
	}
	slices.Sort(tools)
	for _, tool := range tools {
		f := st.Fails[tool]
		out.Failing = append(out.Failing, fmt.Sprintf("%s %s: %s", tool, f.Version, f.Err))
	}
	return out
}
