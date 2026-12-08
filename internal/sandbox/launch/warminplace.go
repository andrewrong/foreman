package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

// warmMaxFiles bounds a live warm version. Warm-ups extend it in place (D-178
// ⑧); past the bound the next warm-up starts a fresh, empty version instead,
// which is also how Go's own cache trimming is replaced (see suppressGoTrim).
const warmMaxFiles = 400_000

// langHashesName records, per language root, the hash of the files that decide
// what its caches hold; an unchanged hash lets the next warm-up skip the root.
const langHashesName = "lang-inputs"

// extendable returns the live version directory when the next warm-up can add
// to it in place: it exists, has the current format and is within the bound.
func extendable(master string) string {
	live, err := LiveVersion(master)
	if err != nil {
		return ""
	}
	dir := filepath.Join(master, live)
	if b, err := os.ReadFile(filepath.Join(dir, warmFormatName)); err != nil || string(b) != warmFormat {
		return ""
	}
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if n++; n > warmMaxFiles {
				return fs.SkipAll
			}
		}
		return nil
	})
	if n > warmMaxFiles {
		return ""
	}
	return dir
}

// suppressGoTrim stamps the Go build cache as just trimmed. The Go command
// deletes entries unused for 5 days when its last trim is a day old; in a
// shared cache that could remove an entry a Run's helper just found. The size
// bound replaces it. Go reads the unix time in trim.txt.
func suppressGoTrim(gocache string) {
	_ = writeFileAtomic(filepath.Join(gocache, "trim.txt"), []byte(strconv.FormatInt(time.Now().Unix(), 10))) // real-clock: the Go command compares trim.txt with its own wall clock
}

// writeFileAtomic writes through a temp file and a rename: a reader sees the
// old or the new content, never a partial file, and a link is replaced, not
// followed.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}

// langInputNames are the files of a language root that decide its caches.
func langInputNames() []string {
	return []string{"pnpm-lock.yaml", "package-lock.json", "yarn.lock", "npm-shrinkwrap.json", "bun.lock", "bun.lockb", "bunfig.toml", "package.json",
		"uv.lock", "pyproject.toml", "requirements.txt", ".python-version", ".node-version", ".nvmrc", "mise.toml", ".tool-versions",
		"pnpm-workspace.yaml", ".npmrc",
		"Cargo.toml", "Cargo.lock", "rust-toolchain", "rust-toolchain.toml", ".cargo/config.toml"}
}

func langKey(l LangWarm) string { return l.Lang + " " + l.Dir }

// langHash hashes what decides the caches of the root: its input files, the
// toolchain files at the repository root, the warm commands and the cache
// mapping (a changed command or toolchain must not keep the old caches). ""
// when no input file exists or one cannot be read (never skipped).
func langHash(src string, l LangWarm) string {
	sum, found, ok := nodemods.HashInputs(src, langInputFiles(l))
	if !ok || !found {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(sum))
	cmds, _ := json.Marshal(l.Commands)
	h.Write(cmds)
	caches, _ := json.Marshal(l.Caches) // map keys are sorted
	h.Write(caches)
	return hex.EncodeToString(h.Sum(nil))
}

func loadLangHashes(root string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(root, langHashesName)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveLangHashes(root string, m map[string]string) error {
	b, _ := json.Marshal(m)
	return writeFileAtomic(filepath.Join(root, langHashesName), b)
}
