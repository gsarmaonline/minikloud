// Package site embeds the public website so the Go binary can serve it.
package site

import "embed"

// FS holds index.html and its assets at the root.
//
//go:embed index.html style.css site.js config.js
var FS embed.FS
