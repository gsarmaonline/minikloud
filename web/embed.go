// Package web embeds the built Vite SPA so the Go binary can serve it.
package web

import (
	"embed"
	"io/fs"
)

// dist/.gitkeep keeps this pattern valid before the first `pnpm build`.
//
//go:embed all:dist
var distFS embed.FS

// Dist returns the built frontend rooted at dist/.
func Dist() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
