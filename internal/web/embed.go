// Package web embeds the built single-page UI and serves it.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

// dist holds the Vite build output (dist/app) plus a .gitkeep so the embed
// pattern always matches, even when the UI has not been built.
//
//go:embed all:dist
var dist embed.FS

const placeholder = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>tally</title></head>
<body>
<h1>tally</h1>
<p>UI not built. Run <code>task build:ui</code> (or <code>task build</code>) and rebuild the binary.</p>
</body>
</html>
`

// Handler returns an http.Handler serving the embedded UI from dist/app, or a
// small "UI not built" page when the UI has not been built into the binary.
func Handler() http.Handler {
	return handler(dist)
}

func handler(root fs.FS) http.Handler {
	app, err := fs.Sub(root, "dist/app")
	if err == nil {
		if _, statErr := fs.Stat(app, "index.html"); statErr == nil {
			return http.FileServerFS(app)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(placeholder))
	})
}
