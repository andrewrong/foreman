package launch

import (
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// PruneWarmCopies is run after a Run directory that outlives its Run (a health
// check's) has been used. It removes what the warm version the directory was
// made from already provides: GOCACHE overlay entries the warm gocache also has
// (entries the base lacks stay, or the next check would compile again); the
// whole overlay when it still holds more than overlayMaxFiles files (the
// warm-up never catches up with some of it; a reset costs one slower check);
// and a language cache (uv, npm ...) that is a full copy (no link marker) of a
// warm one, which the next Run links or clones again (prepareCaches), free; a
// kept copy never sees what a later warm-up adds: ENOTCACHED (D-359).
//
// It does nothing when it cannot prove the warm version is there (no cache
// master, no record of the version, the version gone): the directory is then
// the only copy. The caller must be the only user of the directory. It returns
// the number of entries and directories removed and logs one line either way:
// what it removed with the bytes of the language caches, or why it did nothing
// (D-581: the caller drops the count).
func PruneWarmCopies(pol policy.Policy) int {
	master := pol.ProjectCacheDir()
	if master == "" {
		return pruneSkipped("no cache master")
	}
	runBase := filepath.Dir(pol.GoCache())
	b, err := os.ReadFile(markerPath(master, runBase))
	if err != nil {
		return pruneSkipped("no record of the warm version the directory was made from", "run_dir", runBase, "err", err)
	}
	lease, err := LeaseVersion(master, strings.TrimSpace(string(b)))
	if err != nil {
		return pruneSkipped("the warm version it was made from cannot be leased", "run_dir", runBase, "err", err)
	}
	defer lease.Close()
	entries := pruneOverlay(pol.GoCache(), filepath.Join(lease.Dir, goCacheName))
	capped := capOverlay(pol.GoCache(), overlayMaxFiles)
	dirs, bytes := dropLangCopies(pol, lease)
	slog.Info("warm copies pruned", "run_dir", runBase, "overlay_entries", entries, "overlay_capped_files", capped, "lang_dirs", dirs, "bytes", bytes)
	return entries + capped + dirs
}

func pruneSkipped(reason string, kv ...any) int {
	slog.Info("warm copies not pruned: "+reason, kv...)
	return 0
}

// dropLangCopies removes the language caches of the Run directory that are full
// copies (no link marker) of the leased version's, and returns how many and
// their bytes; the next prepareCaches clones the version again (D-359, D-485).
func dropLangCopies(pol policy.Policy, lease *Lease) (n int, bytes int64) {
	for _, name := range pol.LangCaches() {
		dst, src := pol.LangCache(name), filepath.Join(lease.Dir, name)
		if !isRealDir(dst) || !isDir(src) || isUvCache(dst) != isUvCache(src) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dst, uvLinkedMarker)); err == nil {
			continue // a farm: links and what this Run added
		}
		_, sz := treeSize(dst)
		bytes += sz
		removeAllWritable(dst)
		n++
	}
	return n, bytes
}

// treeSize is the count and bytes of the regular files below dir.
func treeSize(dir string) (files int, bytes int64) {
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		files++
		if fi, err := d.Info(); err == nil {
			bytes += fi.Size()
		}
		return nil
	})
	return files, bytes
}

// overlayMaxFiles bounds the Go cache overlay of a kept Run directory: well
// above what the entries a warm version lacks take at a time (about 16,000
// files for the largest project at the time of writing), well below the
// warmMaxFiles of the base.
const overlayMaxFiles = 40_000

// capOverlay empties the overlay when it holds more than max files and returns
// the number of files removed.
func capOverlay(overlay string, max int) int {
	if !isRealDir(overlay) {
		return 0
	}
	n, _ := treeSize(overlay)
	if n <= max {
		return 0
	}
	removeAllWritable(overlay)
	_ = os.MkdirAll(overlay, 0o700)
	return n
}

func isRealDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// pruneOverlay removes from the Go disk cache overlay the action entries that
// base answers too, then the output files no remaining entry names. Anything
// that is not a well formed entry of the overlay is left alone.
func pruneOverlay(overlay, base string) int {
	if !isRealDir(overlay) || !isDir(base) {
		return 0
	}
	n := 0
	named := map[string]bool{} // output files that surviving entries use
	var outputs []string
	buckets, _ := os.ReadDir(overlay)
	for _, bk := range buckets {
		if bk.IsDir() && len(bk.Name()) == 2 {
			n += pruneBucket(overlay, base, bk.Name(), named, &outputs)
		}
	}
	for _, p := range outputs {
		if !named[p] && os.Remove(p) == nil {
			n++
		}
	}
	return n
}

// pruneBucket removes the action entries of one bucket directory of overlay
// that base answers, and collects into named the output files of the entries
// that stay and into outputs every output file of the bucket.
func pruneBucket(overlay, base, bucket string, named map[string]bool, outputs *[]string) int {
	n := 0
	files, _ := os.ReadDir(filepath.Join(overlay, bucket))
	for _, f := range files {
		name := f.Name()
		p := filepath.Join(overlay, bucket, name)
		if strings.HasSuffix(name, "-d") {
			*outputs = append(*outputs, p)
			continue
		}
		aid, ok := entryID(name, "-a")
		if !ok || !strings.HasSuffix(name, "-a") {
			continue
		}
		if _, _, _, _, ok := lookupEntry(base, aid); ok {
			if os.Remove(p) == nil {
				n++
			}
			continue
		}
		if oid, _, _, dp, ok := lookupEntry(overlay, aid); ok && oid != nil {
			named[dp] = true
		}
	}
	return n
}

// entryID is the id in the file name <64 hex digits><suffix> of a cache entry.
func entryID(name, suffix string) ([]byte, bool) {
	id, err := hex.DecodeString(strings.TrimSuffix(name, suffix))
	return id, err == nil && len(id) == 32
}
