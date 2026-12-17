// Package webui embeds the built web UI (D-490). The frontend source is in
// this directory (package.json, src/); `pnpm build` writes web/dist, which
// git ignores: the deploy host builds it before go build. A committed
// dist/.keep keeps the embed valid, so go build and go test work
// without node, and the binary then serves the "not built" page.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

//go:embed unbuilt.html
var unbuilt []byte

// Dist is the built UI and whether it exists (dist/index.html).
func Dist() (fsys fs.FS, built bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return sub, false
	}
	return sub, true
}

// Unbuilt is the page served in place of the UI when it is not built.
func Unbuilt() []byte { return unbuilt }
