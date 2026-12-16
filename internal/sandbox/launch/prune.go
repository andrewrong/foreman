package launch

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// PruneWarmCopies is run when a Run directory that outlives its Run (a health
// check's, which keeps its caches for the next check) has just been used. It
// removes what the warm version the directory was made from already provides,
// so the directory does not grow by a copy of the warm cache for ever:
//
//   - GOCACHE overlay entries that the warm gocache also has (a copy from
//     before D-178, or an entry the warm-up has since caught up with). The
//     overlay is read before the base, so nothing the Run needs is lost: the
//     base answers the same action id. Entries the base lacks stay: dropping
//     them would make the next check compile again.
//   - the whole overlay when, after that, it still holds more than
//     overlayMaxFiles files. What stays after the pruning is what the warm
//     version lacks (a test result, an entry of a head not warmed yet); the
//     warm-up never catches up with some of it, so without a bound the
//     directory grows with every new head. A reset costs one slower check, and
//     only for entries the warm version does not have.
//   - a language cache (uv, npm ...) that is a full copy (no link marker) of a
//     warm one. The next Run links or clones it again (prepareCaches), free; a
//     kept copy never sees what a later warm-up adds: ENOTCACHED (D-359).
//
// It does nothing, and is safe to call, when it cannot prove the warm version
// is there (no cache master, no record of the version, the version gone): then
// the directory is the only copy of the caches. The caller must be the only
// user of the directory (health checks run one at a time per directory). It
// returns the number of entries and directories removed.
func PruneWarmCopies(pol policy.Policy) int {
	master := pol.ProjectCacheDir()
	if master == "" {
		return 0
	}
	runBase := filepath.Dir(pol.GoCache())
	b, err := os.ReadFile(markerPath(master, runBase))
	if err != nil {
		return 0
	}
	lease, err := LeaseVersion(master, strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	defer lease.Close()
	n := pruneOverlay(pol.GoCache(), filepath.Join(lease.Dir, goCacheName))
	n += capOverlay(pol.GoCache(), overlayMaxFiles)
	return n + dropLangCopies(pol, lease)
}

// dropLangCopies removes the language caches of the Run directory that are full
// copies (no link marker) of the leased warm version's, and returns how many. A
// copy made before any version was warm holds only what npm wrote into it
// (_logs), and one made from an older version lacks what the warm-up added
// since: the next prepareCaches clones the leased version again (D-359, D-485).
func dropLangCopies(pol policy.Policy, lease *Lease) int {
	n := 0
	for _, name := range pol.LangCaches() {
		dst, src := pol.LangCache(name), filepath.Join(lease.Dir, name)
		if !isRealDir(dst) || !isDir(src) || isUvCache(dst) != isUvCache(src) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dst, uvLinkedMarker)); err == nil {
			continue // a farm: links and what this Run added
		}
		removeAllWritable(dst)
		n++
	}
	return n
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
	n := 0
	_ = filepath.WalkDir(overlay, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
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
