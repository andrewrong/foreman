package model

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// CmdTimesFile is the file in a check Run's directory where the check stage
// appends one JSON line per L0 or acceptance command it ran (D-541 3).
const CmdTimesFile = "cmdtimes.jsonl"

// MaxCmdLabel bounds a command label; StoredCmdTimes bounds the entries kept on
// the run row. Neither keeps logs: only label, start, wall time and exit.
const (
	MaxCmdLabel    = 100
	StoredCmdTimes = 10
)

// CmdTime is the wall time of one check command. In CmdTimesFile StartMS is the
// start in Unix milliseconds; on the run row it is the offset from the first command.
type CmdTime struct {
	Phase   string `json:"p"` // "l0" or "acceptance"
	Label   string `json:"l"`
	StartMS int64  `json:"s"`
	DurMS   int64  `json:"d"`
	Exit    int    `json:"x"` // -1: not started or killed by a signal
}

var absPath = regexp.MustCompile(`/[^\s"';|&()<>]+`)

// CmdLabel is the label of a command line: absolute paths shrink to their base
// name (no host path in a stored label) and the text is cut to MaxCmdLabel runes.
func CmdLabel(argv []string) string {
	s := absPath.ReplaceAllStringFunc(strings.Join(argv, " "), func(p string) string {
		return p[strings.LastIndex(p, "/")+1:]
	})
	return cutLabel(strings.Join(strings.Fields(s), " "))
}

// cutLabel keeps at most MaxCmdLabel runes, ending in an ellipsis when cut.
func cutLabel(s string) string {
	if r := []rune(s); len(r) > MaxCmdLabel {
		return string(r[:MaxCmdLabel-1]) + "…"
	}
	return s
}

// ParseCmdTimes reads the stored JSON array or the JSON lines of CmdTimesFile;
// anything unreadable gives no entries.
func ParseCmdTimes(s string) []CmdTime {
	s = strings.TrimSpace(s)
	var out []CmdTime
	if strings.HasPrefix(s, "[") {
		if json.Unmarshal([]byte(s), &out) != nil {
			return nil
		}
		return out
	}
	for _, line := range strings.Split(s, "\n") {
		var c CmdTime
		if json.Unmarshal([]byte(line), &c) == nil && c.Label != "" {
			out = append(out, c)
		}
	}
	return out
}

// SlowestCmdTimes turns the lines of CmdTimesFile into the JSON stored on the
// run row: the n slowest entries, slowest first, start as an offset from the
// earliest command, labels cut. It is "" when there is nothing to store.
func SlowestCmdTimes(jsonl string, n int) string {
	all := ParseCmdTimes(jsonl)
	if len(all) == 0 {
		return ""
	}
	first := all[0].StartMS
	for _, c := range all {
		first = min(first, c.StartMS)
	}
	for i := range all {
		all[i].StartMS -= first
		all[i].Label = cutLabel(all[i].Label)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].DurMS > all[j].DurMS })
	if len(all) > n {
		all = all[:n]
	}
	raw, _ := json.Marshal(all)
	return string(raw)
}
