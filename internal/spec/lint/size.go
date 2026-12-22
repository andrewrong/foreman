package lint

import "strconv"

// maxDecisionFileBytes is the size at which a decision file must be split. The
// privguard P3 limit is 1 MiB per file (D-566); failing at 800 KiB leaves room
// to do the split in a normal task instead of when no new entry fits (D-576).
const maxDecisionFileBytes = 800 << 10

// checkDecisionSizes reports every decision file (decisions.yaml and all
// shards) at or over the threshold, with the instruction that fixes it.
func checkDecisionSizes(files []specFile) []Finding {
	var out []Finding
	for _, f := range files {
		if (f.rel != decisionsFile && !isShard(f.rel)) || len(f.raw) < maxDecisionFileBytes {
			continue
		}
		out = append(out, Finding{"F7", f.rel, "", "file is " + strconv.Itoa(len(f.raw)) + " bytes, over the " + strconv.Itoa(maxDecisionFileBytes>>10) +
			" KiB guard (privguard allows 1 MiB): split it now, moving whole entries in order into " + activeDir + "D-<first>-<last>.yaml (or " + archiveDir + " for superseded ones) and keeping the newest ids in decisions.yaml"})
	}
	return out
}
