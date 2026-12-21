package lint

import (
	"regexp"
	"strconv"
	"strings"
)

// endsFrom is the first decision number that must close with an end marker.
// Older entries predate the convention and stay as they are (F7: append-only).
const endsFrom = 203

var (
	entryStartRe = regexp.MustCompile(`^  - id: (D-(\d+))\s*$`)
	entryEndRe   = regexp.MustCompile(`^    # end (D-\d+)\s*$`)
)

// checkDecisionEnds implements the F7 end-marker convention. Every decision from D-203 on ends
// with the line "    # end D-nnn" naming its own id. The marker is unique per entry, so a text
// diff cannot slide an appended entry past the shared "status: active" line of its neighbour,
// and .gitattributes can merge two branches that both append with the built-in union driver
// (a union of two appended blocks is then always two whole entries). A union result that lost
// or mixed lines fails here, or on the status and duplicate-id rules, instead of passing silently.
func checkDecisionEnds(files []specFile) []Finding {
	var out []Finding
	for _, f := range files {
		if (f.rel != decisionsFile && f.rel != archiveFile) || f.raw == nil {
			continue
		}
		curID, curNum, last := "", 0, ""
		flush := func() {
			if curID == "" || curNum < endsFrom {
				return
			}
			if last != "    # end "+curID {
				out = append(out, Finding{"F7", f.rel, curID, `entry must end with the line "    # end ` + curID + `" (end-marker convention)`})
			}
		}
		for _, line := range strings.Split(string(f.raw), "\n") {
			line = strings.TrimRight(line, " \t\r")
			if m := entryStartRe.FindStringSubmatch(line); m != nil {
				flush()
				curID = m[1]
				curNum, _ = strconv.Atoi(m[2])
				last = ""
				continue
			}
			if m := entryEndRe.FindStringSubmatch(line); m != nil && m[1] != curID {
				out = append(out, Finding{"F7", f.rel, m[1], "end marker inside entry " + curID + " names another id (a merge mixed two entries)"})
			}
			if line != "" {
				last = line
			}
		}
		flush()
	}
	return out
}
