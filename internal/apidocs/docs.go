// Package apidocs serves the OpenAPI document and Swagger UI for it. The
// routes must sit behind the UI authentication.
//
// swagger/swagger-ui-bundle.js, swagger-ui.css, LICENSE and NOTICE are from
// swagger-ui-dist 5.36.0 (Apache-2.0), unchanged.
package apidocs

import (
	"embed"
	"net/http"

	httpapi "fleetwork/internal/api/http"
)

//go:embed openapi.yaml
var document []byte

//go:embed swagger
var files embed.FS

// The router's policy plus data: images, which the stylesheet uses.
const pagePolicy = "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; " +
	"form-action 'self'; frame-ancestors 'none'"

var assets = map[string]string{
	"swagger-ui-bundle.js": "text/javascript; charset=utf-8",
	"swagger-ui.css":       "text/css; charset=utf-8",
	"start.js":             "text/javascript; charset=utf-8",
	"page.css":             "text/css; charset=utf-8",
	"LICENSE":              "text/plain; charset=utf-8",
	"NOTICE":               "text/plain; charset=utf-8",
}

// Document returns the OpenAPI document.
func Document() []byte { return append([]byte(nil), document...) }

// Handler serves GET /api/, /api/v1/openapi.yaml and /api/assets/{file}.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", pagePolicy)
		serve(w, r, "index.html", "text/html; charset=utf-8")
	})
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		_, _ = w.Write(document)
	})
	mux.HandleFunc("GET /api/assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		contentType, ok := assets[name]
		if !ok {
			httpapi.WriteProblem(w, http.StatusNotFound, "no such file")

			return
		}
		// Only the signed-in browser may keep it.
		w.Header().Set("Cache-Control", "private, max-age=3600")
		serve(w, r, name, contentType)
	})

	return mux
}

func serve(w http.ResponseWriter, _ *http.Request, name, contentType string) {
	data, err := files.ReadFile("swagger/" + name)
	if err != nil {
		httpapi.WriteProblem(w, http.StatusNotFound, "no such file")

		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data) //nolint:gosec // An embedded file of the fixed list.
}
