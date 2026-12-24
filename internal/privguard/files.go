package privguard

import (
	"bytes"
	"path"
	"strings"
)

// MaxFileBytes is the P3 size limit for one file (1 MiB).
const MaxFileBytes = 1 << 20

// Size caps of the small non-screenshot assets P3 lets through (D-589).
const (
	MaxImageBytes = 64 << 10  // images
	MaxMediaBytes = 256 << 10 // audio and fonts
)

func allowedExts() map[string]bool {
	return map[string]bool{
		".go": true, ".mod": true, ".sum": true, ".md": true, ".yaml": true, ".yml": true,
		".json": true, ".jsonl": true, ".sql": true, ".rb": true, ".txt": true, ".toml": true,
		".sh": true, ".html": true, ".css": true, ".js": true, ".ts": true, ".tsx": true, ".tmpl": true,
	}
}

func allowedBases() map[string]bool {
	return map[string]bool{
		"Makefile": true, "LICENSE": true, "CODEOWNERS": true, "Dockerfile": true,
		".gitignore": true, ".gitattributes": true, ".editorconfig": true,
		".python-version": true, ".rgignore": true, ".keep": true, ".gitkeep": true,
	}
}

// forbiddenExts are rejected even if someone adds them to the allowlist: keys,
// databases, unscaled photos and archives. Small assets are the exception (D-589).
func forbiddenExts() map[string]bool {
	return map[string]bool{
		".db": true, ".sqlite": true, ".sqlite3": true, ".pem": true, ".key": true, ".p12": true,
		".pfx": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
		".bmp": true, ".heic": true, ".ico": true, ".zip": true, ".tar": true, ".gz": true,
		".tgz": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true, ".exe": true,
		".dll": true, ".so": true, ".dylib": true, ".a": true, ".o": true,
	}
}

func magics() [][]byte {
	return [][]byte{
		[]byte("\x7fELF"),
		{0xfe, 0xed, 0xfa, 0xce}, {0xfe, 0xed, 0xfa, 0xcf}, // Mach-O
		{0xce, 0xfa, 0xed, 0xfe}, {0xcf, 0xfa, 0xed, 0xfe},
		{0xca, 0xfe, 0xba, 0xbe}, // Mach-O universal
	}
}

// checkFile applies P3 to one file: file type, size and binary content. The
// directory part of name is ignored on purpose (no path exemptions).
func checkFile(name string, content []byte) []Finding {
	return checkFileKnown(name, content, nil)
}

// checkFileKnown is checkFile with known: the extensions and base names
// already tracked in the project at the scan base (D-131: a managed project's
// existing file types are its own allowlist; a new type is still refused).
// Forbidden types stay forbidden whatever the project tracks.
func checkFileKnown(name string, content []byte, known map[string]bool) []Finding {
	var out []Finding
	add := func(kind string) { out = append(out, Finding{Rule: RuleFiles, Kind: kind, File: name}) }
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	ext := strings.ToLower(path.Ext(base))
	caps := assetCaps()
	limit, isAsset := caps[ext]
	switch {
	case envTemplate(base):
	case base == ".env" || strings.HasPrefix(base, ".env."):
		add("forbidden-file")
	case isAsset:
		if screenshotName(name) || len(content) > limit {
			add("forbidden-file")
		}
	case forbiddenExts()[ext]:
		add("forbidden-file")
	case !allowedExts()[ext] && !allowedBases()[base] && !known[ext] && !known[base]:
		add("file-type-not-allowed")
	}
	if len(content) > MaxFileBytes {
		add("too-large")
	}
	if binaryAsset(ext) {
		if hasMagic(content) { // a native binary is not an asset by its name
			add("binary")
		}
	} else if isBinary(content) {
		add("binary")
	}
	return out
}

// A PE file starts with MZ and always has NUL bytes in its header, so the NUL
// check below covers it without rejecting text that merely starts with MZ.
func isBinary(b []byte) bool {
	if hasMagic(b) {
		return true
	}
	head := b
	if len(head) > 8000 {
		head = head[:8000]
	}
	return bytes.IndexByte(head, 0) >= 0
}

func hasMagic(b []byte) bool {
	for _, m := range magics() {
		if bytes.HasPrefix(b, m) {
			return true
		}
	}
	return false
}
