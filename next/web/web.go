// Package web embeds the statically exported Next.js frontend (next/web-src →
// next/web/dist) into the safeguard-next binary. The `all:` prefix is required
// so the Next `_next/static` asset directory (leading underscore) is included.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var content embed.FS

// FS returns an http.FileSystem rooted at dist/.
func FS() http.FileSystem {
	sub, err := fs.Sub(content, "dist")
	if err != nil {
		return nil
	}
	return http.FS(sub)
}
