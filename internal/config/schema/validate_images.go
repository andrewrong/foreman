package schema

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ApprovedImage is one image the owner has looked at and approved: only this
// content at this repo path passes the privacy image rules (D-636).
type ApprovedImage struct {
	Path   string `toml:"path" json:"path"`
	SHA256 string `toml:"sha256" json:"sha256"`
}

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// approvedImages refuses an entry that could never match or that reads like a
// glob or a directory: a list the owner wrote must not be a silent no-op.
func (c *checker) approvedImages(list []ApprovedImage) {
	for i, a := range list {
		at := fmt.Sprintf("approved_image[%d].", i)
		p := a.Path
		if p == "" || p == "." || p == ".." || path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "../") || strings.ContainsAny(p, `\*?[`) {
			c.bad(at+"path", "want one file path relative to the repository root, got %q", p)
		}
		if !sha256RE.MatchString(a.SHA256) {
			c.bad(at+"sha256", "want 64 lowercase hex characters, got %q", a.SHA256)
		}
	}
}
