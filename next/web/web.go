// Package web embeds the compiled minimal frontend into the safeguard-next binary.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist
var content embed.FS

// FS returns an http.FileSystem rooted at dist/ for serving index.html, app.css, app.js.
func FS() http.FileSystem {
	sub, err := fs.Sub(content, "dist")
	if err != nil {
		return nil
	}
	return http.FS(sub)
}
