// Package frontend serves the built web interface embedded in the binary.
package frontend

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// The files a browser asks for to install the interface as an app. Their names
// stay the same from one version to the next, so they are checked every time.
var appFiles = map[string]bool{
	"manifest.webmanifest": true, "favicon.svg": true, "apple-touch-icon.png": true,
	"icon-192.png": true, "icon-512.png": true, "icon-maskable-512.png": true,
}

// Handler serves the embedded files. Paths that are not files get index.html,
// so that the application's own routes survive a reload. The page names the
// server's version; the file names of its assets tell that much already.
func Handler(version string) http.Handler {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // The directory is embedded above.
	}

	return handler(files, version)
}

func handler(files fs.FS, version string) http.Handler {
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err)
	}
	// The interface compares this with what the API says, to notice that it is
	// older than the server. The page is never cached without asking.
	index = bytes.Replace(index, []byte("</head>"),
		[]byte(`<meta name="fleetwork-version" content="`+html.EscapeString(version)+`">`+"\n</head>"), 1)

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
		switch {
		case asset:
			// Asset names carry a content hash.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case appFiles[name]:
			w.Header().Set("Cache-Control", "no-cache")
		}
		// Not every system knows this type.
		if name == "manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		http.ServeFileFS(w, r, files, name) //nolint:gosec // Cleaned above, and confined to the embedded files.
	})
}
