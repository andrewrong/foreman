package lint

import (
	"sort"
	"strings"
)

// archiveFile holds the decisions whose status is superseded (D-566). With
// decisions.yaml it is one decision set: ids, supersedes, amends and
// retires_tests resolve across both files, and an id lives in exactly one.
const archiveFile = "decisions-archive.yaml"

// mergeArchive folds the archive's entries into the decision list of
// decisions.yaml, so every rule that reads the decision set sees both files,
// and reports an archive entry that is not superseded or whose id is also in
// decisions.yaml. The archive stays in files for the per-file rules.
func mergeArchive(files []specFile) []Finding {
	ai, di := -1, -1
	for i, f := range files {
		switch f.rel {
		case archiveFile:
			ai = i
		case decisionsFile:
			di = i
		}
	}
	if ai < 0 || di < 0 {
		return nil
	}
	cur := items(files, decisionsFile, "decisions")
	have := map[string]bool{}
	for _, d := range cur {
		have[str(d["id"])] = true
	}
	var out []Finding
	merged := make([]any, 0, len(cur))
	for _, d := range items(files, archiveFile, "decisions") {
		id := str(d["id"])
		if have[id] {
			out = append(out, Finding{"F1", archiveFile, id, "also defined in " + decisionsFile + "; an id lives in exactly one of " + decisionsFile + " and " + archiveFile})
			continue
		}
		if !isSuperseded(d) {
			out = append(out, Finding{"F7", archiveFile, id, "only superseded entries belong in " + archiveFile})
		}
		merged = append(merged, d)
	}
	for _, d := range cur {
		merged = append(merged, d)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return decNum(strings.TrimSpace(str(asMap(merged[i])["id"]))) < decNum(strings.TrimSpace(str(asMap(merged[j])["id"])))
	})
	root := map[string]any{}
	for k, v := range asMap(files[di].root) {
		root[k] = v
	}
	root["decisions"] = merged
	files[di].root = root
	return out
}
