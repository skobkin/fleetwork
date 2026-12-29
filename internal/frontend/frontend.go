// Package frontend serves the built web interface embedded in the binary.
package frontend

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the embedded files. Paths that are not files get index.html,
// so that the application's own routes survive a reload.
func Handler() http.Handler {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // The directory is embedded above.
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		asset := strings.HasPrefix(name, "assets/")
		if info, err := fs.Stat(files, name); err != nil || info.IsDir() || name == "index.html" {
			if asset {
				http.NotFound(w, r)

				return
			}
			// ServeFileFS would redirect these paths, so write the page itself.
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(index)

			return
		}
		if asset {
			// Asset names carry a content hash.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, files, name) //nolint:gosec // Cleaned above, and confined to the embedded files.
	})
}
