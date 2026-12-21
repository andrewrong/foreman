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
// the 1 MiB file limit. With decisions.yaml the shards are one decision set:
// ids, supersedes, amends and retires_tests resolve across all of them, and an
// id lives in exactly one file, inside the range its file name gives.
const archiveDir = "decisions-archive/"

var shardRe = regexp.MustCompile(`^D-(\d+)-(\d+)\.yaml$`)

func isShard(rel string) bool { return strings.HasPrefix(rel, archiveDir) }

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
// and reports a shard entry that is not superseded, is outside its shard's
// range, or whose id is also defined elsewhere. The shards stay in files for
// the per-file rules.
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
	var out []Finding
	merged := make([]any, 0, len(cur))
	for _, f := range files {
		if !isShard(f.rel) {
			continue
		}
		lo, hi, ok := shardRange(f.rel)
		if !ok {
			out = append(out, Finding{"F7", f.rel, "", "archive shard name must be D-<first>-<last>.yaml"})
		}
		for _, d := range items(files, f.rel, "decisions") {
			id := str(d["id"])
			if other, dup := have[id]; dup {
				out = append(out, Finding{"F1", f.rel, id, "also defined in " + other + "; an id lives in exactly one decision file"})
				continue
			}
			have[id] = f.rel
			if !isSuperseded(d) {
				out = append(out, Finding{"F7", f.rel, id, "only superseded entries belong in the archive"})
			}
			if n := decNum(id); ok && (n < lo || n > hi) {
				out = append(out, Finding{"F7", f.rel, id, "id is outside the range of its shard " + path.Base(f.rel)})
			}
			merged = append(merged, d)
		}
	}
	for _, d := range cur {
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
