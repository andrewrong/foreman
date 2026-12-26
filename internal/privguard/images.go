package privguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
)

// ApprovedImage is one image version the owner approved (D-636): a
// repository-relative path and the SHA-256 of the content. Both must match.
type ApprovedImage struct{ Path, SHA256 string }

func imageExts() []string {
	return []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".svg"}
}

// approvable reports whether an entry may exempt name: an image, and not an
// env file that merely ends like one.
func approvable(name string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(name, `\`, "/")))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return false
	}
	for _, e := range imageExts() {
		if path.Ext(base) == e {
			return true
		}
	}
	return false
}

// checkFiles is checkFileKnown with the owner's approved images (D-636): the
// image refusal (size or screenshot name) of an approved version is dropped,
// any other carries the entry that would approve it. Every other finding,
// MaxFileBytes included, stays.
func (sc *Scanner) checkFiles(name string, content []byte, known map[string]bool) []Finding {
	found := checkFileKnown(name, content, known)
	if !approvable(name) || len(content) > MaxFileBytes {
		return found
	}
	var out []Finding
	for _, f := range found {
		if f.Kind == "forbidden-file" {
			sum := sha256.Sum256(content)
			f.Image = ApprovedImage{Path: name, SHA256: hex.EncodeToString(sum[:])}
			if sc.approved[f.Image] {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// ImageNotes is one line per refused image version that the owner could
// approve, from which the configuration entry can be written.
func ImageNotes(fs []Finding) []string {
	return imageNotes(fs, "The owner can approve exactly this version ([[approved_image]] in the project configuration): ")
}

// OwnerImageNotes is ImageNotes for the owner.
func OwnerImageNotes(fs []Finding) []string {
	return imageNotes(fs, "看过这张图后，可在项目配置里加 [[approved_image]] 批准这一版本：")
}

func imageNotes(fs []Finding, lead string) []string {
	var out []string
	seen := map[ApprovedImage]bool{}
	for _, f := range fs {
		if i := f.Image; i != (ApprovedImage{}) && !seen[i] {
			seen[i] = true
			out = append(out, fmt.Sprintf("%spath = %q, sha256 = %q", lead, i.Path, i.SHA256))
		}
	}
	return out
}
