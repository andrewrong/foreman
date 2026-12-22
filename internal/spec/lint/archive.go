package lint

import (
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// archiveDir holds the decisions whose status is superseded, sharded by id
// range (D-566): decisions-archive/D-001-200.yaml and so on, so no shard nears
// the 1 MiB file limit. activeDir holds the frozen id ranges of the rest
// (D-576): decisions/D-001-200.yaml and so on, while decisions.yaml keeps the
// newest ids and takes every append. With decisions.yaml the shards are one
// decision set: ids, supersedes, amends and retires_tests resolve across all
// of them, and an id lives in exactly one file, inside the range its file name
// gives.
const (
	archiveDir = "decisions-archive/"
	activeDir  = "decisions/"
)

var shardRe = regexp.MustCompile(`^D-(\d+)-(\d+)\.yaml$`)

func isArchive(rel string) bool { return strings.HasPrefix(rel, archiveDir) }
func isShard(rel string) bool   { return isArchive(rel) || strings.HasPrefix(rel, activeDir) }

// shardRange returns the id range in a shard's file name.
func shardRange(rel string) (lo, hi int, ok bool) {
	m := shardRe.FindStringSubmatch(path.Base(rel))
	if m == nil {
		return 0, 0, false
	}
	lo, _ = strconv.Atoi(m[1])
	hi, _ = strconv.Atoi(m[2])
	return lo, hi, true
}

// mergeArchive folds the entries of every archive shard into the decision list
// of decisions.yaml, so every rule that reads the decision set sees all files,
// and reports an archive entry that is not superseded, a shard entry outside
// its shard's range, an id also defined elsewhere, a decisions.yaml entry
// inside a frozen range, and a decision file near the size limit. The shards
// stay in files for the per-file rules.
func mergeArchive(files []specFile) []Finding {
	di := -1
	for i, f := range files {
		if f.rel == decisionsFile {
			di = i
		}
	}
	if di < 0 {
		return nil
	}
	cur := items(files, decisionsFile, "decisions")
	have := map[string]string{}
	for _, d := range cur {
		have[str(d["id"])] = decisionsFile
	}
	out := checkDecisionSizes(files)
	merged := make([]any, 0, len(cur))
	for _, f := range files {
		if isShard(f.rel) {
			var fs []Finding
			merged, fs = foldShard(files, f.rel, have, merged)
			out = append(out, fs...)
		}
	}
	frozen := frozenTop(files)
	for _, d := range cur {
		if id := str(d["id"]); decNum(id) <= frozen {
			out = append(out, Finding{"F7", decisionsFile, id, "id is inside a frozen shard range of " + activeDir + " (up to D-" + strconv.Itoa(frozen) + "); decisions.yaml takes only newer ids"})
		}
		merged = append(merged, d)
	}
	sort.SliceStable(merged, func(i, j int) bool {
		return decNum(str(asMap(merged[i])["id"])) < decNum(str(asMap(merged[j])["id"]))
	})
	root := map[string]any{}
	for k, v := range asMap(files[di].root) {
		root[k] = v
	}
	root["decisions"] = merged
	files[di].root = root
	return out
}

// foldShard appends the entries of one shard to merged and reports the ones
// that are duplicates, misplaced in the archive, or outside the shard's range.
func foldShard(files []specFile, rel string, have map[string]string, merged []any) ([]any, []Finding) {
	var out []Finding
	lo, hi, ok := shardRange(rel)
	if !ok {
		out = append(out, Finding{"F7", rel, "", "shard name must be D-<first>-<last>.yaml"})
	}
	for _, d := range items(files, rel, "decisions") {
		id := str(d["id"])
		if other, dup := have[id]; dup {
			out = append(out, Finding{"F1", rel, id, "also defined in " + other + "; an id lives in exactly one decision file"})
			continue
		}
		have[id] = rel
		if isArchive(rel) && !isSuperseded(d) {
			out = append(out, Finding{"F7", rel, id, "only superseded entries belong in the archive"})
		}
		if n := decNum(id); ok && (n < lo || n > hi) {
			out = append(out, Finding{"F7", rel, id, "id is outside the range of its shard " + path.Base(rel)})
		}
		merged = append(merged, d)
	}
	return merged, out
}

// frozenTop is the highest id the frozen active shards own; 0 without shards.
func frozenTop(files []specFile) int {
	top := 0
	for _, f := range files {
		if _, hi, ok := shardRange(f.rel); ok && strings.HasPrefix(f.rel, activeDir) {
			top = max(top, hi)
		}
	}
	return top
}
