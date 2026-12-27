package model

import (
	"cmp"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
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

// CmdTime is the time of one check command. In CmdTimesFile StartMS is the
// start in Unix milliseconds; on the run row it is the offset from the first command.
type CmdTime struct {
	Phase   string `json:"p"`           // PhaseL0, PhaseAcceptance or PhaseReplay
	Kind    string `json:"k,omitempty"` // CmdKind (D-641)
	Label   string `json:"l"`
	StartMS int64  `json:"s"`
	DurMS   int64  `json:"d"`
	CPUMS   int64  `json:"c,omitempty"` // user+system of the process tree it waited for; 0: unrecorded
	Exit    int    `json:"x"`           // -1: not started or killed by a signal
}

// The phases of a check Run's commands and their categories (D-641).
const (
	PhaseL0         = "l0"
	PhaseAcceptance = "acceptance"
	PhaseReplay     = "replay" // the red-green replay

	KindTest    = "test"
	KindLint    = "lint"
	KindInstall = "install"
	KindOther   = "other"
)

// CmdPhase is the phase of a command of the acceptance job or the replay.
func CmdPhase(acceptance, replay bool) string {
	switch {
	case replay:
		return PhaseReplay
	case acceptance:
		return PhaseAcceptance
	}
	return PhaseL0
}

var (
	cmdSegment = regexp.MustCompile(`&&|\|\||[;|\n]`)
	installCmd = regexp.MustCompile(`\b(npm (ci|install)|(pnpm|yarn|bun) install|go mod download|pip3? install|uv (sync|pip)|mise install|cargo fetch)\b`)
	testCmd    = regexp.MustCompile(`\b((go|cargo|bun|deno|swift|make|npm|pnpm|yarn)( run)? test|pytest|vitest|jest|unittest|node --test)\b`)
	lintCmd    = regexp.MustCompile(`\b(go vet|golangci-lint|eslint|ruff|gofmt|goimports|tsc|mypy|shellcheck|lint|arch)\b`)
)

// CmdKind sorts a command line by what most of its time goes to: a part that
// installs counts as install, and among the other parts tests outrank lint. A
// configured prepare step is install whatever it says.
func CmdKind(argv []string, prepare bool) string {
	if prepare {
		return KindInstall
	}
	kind := KindOther
	for _, s := range cmdSegment.Split(strings.Join(argv, " "), -1) {
		switch {
		case installCmd.MatchString(s):
			if kind == KindOther {
				kind = KindInstall
			}
		case testCmd.MatchString(s):
			return KindTest
		case lintCmd.MatchString(s):
			kind = KindLint
		}
	}
	return kind
}

// LintOnly says that every part of the command is a lint (D-655).
func LintOnly(argv []string) bool {
	return !slices.ContainsFunc(cmdSegment.Split(strings.Join(argv, " "), -1), func(seg string) bool {
		return CmdKind([]string{seg}, false) != KindLint
	})
}

// CPUMillis is d in milliseconds rounded up, so that a measured command never
// reads as unrecorded (0).
func CPUMillis(d time.Duration) int64 {
	return int64((d + time.Millisecond - 1) / time.Millisecond)
}

// CmdTotal sums every command of one phase and category of a check Run.
type CmdTotal struct {
	Phase  string `json:"p"`
	Kind   string `json:"k"`
	Count  int    `json:"n"`
	WallMS int64  `json:"d"`
	CPUMS  int64  `json:"c"`
}

// CmdRecord is the runs.cmd_times column: of a check Run its slowest commands
// and the totals of all of them, of a model Run the CPU of its session's process
// tree (D-641).
type CmdRecord struct {
	Cmds   []CmdTime  `json:"cmds,omitempty"`
	Totals []CmdTotal `json:"totals,omitempty"`
	CPUMS  int64      `json:"cpu_ms,omitempty"`
}

// JSON is the stored form, "" when there is nothing to store.
func (r CmdRecord) JSON() string {
	if len(r.Cmds) == 0 && r.CPUMS == 0 {
		return ""
	}
	raw, _ := json.Marshal(r)
	return string(raw)
}

// ParseCmdRecord reads the column, also the bare array stored before D-641;
// anything unreadable is an empty record.
func ParseCmdRecord(s string) CmdRecord {
	var r CmdRecord
	if s = strings.TrimSpace(s); strings.HasPrefix(s, "[") {
		r.Cmds = ParseCmdTimes(s)
	} else if json.Unmarshal([]byte(s), &r) != nil {
		return CmdRecord{}
	}
	return r
}

func totals(all []CmdTime) []CmdTotal {
	sum := map[[2]string]CmdTotal{}
	for _, c := range all {
		k := [2]string{c.Phase, cmp.Or(c.Kind, KindOther)}
		t := sum[k]
		t.Phase, t.Kind, t.Count, t.WallMS, t.CPUMS = k[0], k[1], t.Count+1, t.WallMS+c.DurMS, t.CPUMS+c.CPUMS
		sum[k] = t
	}
	return slices.SortedFunc(maps.Values(sum), func(a, b CmdTotal) int { return cmp.Or(cmp.Compare(a.Phase, b.Phase), cmp.Compare(a.Kind, b.Kind)) })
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

// StoreCmdTimes turns the lines of CmdTimesFile into the JSON stored on the
// run row: the totals of all of them, and the n slowest entries, slowest first,
// start as an offset from the earliest command, labels cut. It is "" when there
// is nothing to store.
func StoreCmdTimes(jsonl string, n int) string {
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
	return CmdRecord{Totals: totals(all), Cmds: all[:min(len(all), n)]}.JSON()
}
