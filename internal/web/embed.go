// Package web embeds the built single-page UI and serves it.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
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
//
// It serves files only (GET and HEAD). The router uses hash history, so no
// SPA fallback is needed. Vite's content-hashed files under /assets/ are
// cached for a year; everything else (index.html) is revalidated on every
// load, so an update shows up at once. Authentication and the security
// headers are added by internal/api/server around this handler.
func Handler() http.Handler {
	return handler(dist)
}

// Built reports whether the UI was built into this binary.
func Built() bool {
	_, err := fs.Stat(dist, "dist/app/index.html")
	return err == nil
}

func handler(root fs.FS) http.Handler {
	app, err := fs.Sub(root, "dist/app")
	if err == nil {
		if _, statErr := fs.Stat(app, "index.html"); statErr == nil {
			files := http.FileServerFS(app)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					w.Header().Set("Allow", "GET, HEAD")
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				if strings.HasPrefix(r.URL.Path, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
			})
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(placeholder))
	})
}
