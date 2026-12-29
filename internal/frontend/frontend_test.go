package frontend

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func get(path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	Handler("1.2.3").ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))

	return w
}

// The page says which version served it, so that it can tell when the server
// has become another one.
func TestPageNamesItsVersion(t *testing.T) {
	// The committed page, with no build of the interface.
	for _, path := range []string{"/", "/index.html", "/sessions/7"} {
		if body := get(path).Body.String(); !strings.Contains(body, `<meta name="fleetwork-version" content="1.2.3">`+"\n</head>") {
			t.Errorf("%s: %s", path, body)
		}
	}

	files := fstest.MapFS{"index.html": {Data: []byte("<html><head></head><body></body></html>")}}
	w := httptest.NewRecorder()
	handler(files, `1"><script>`).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	want := `<html><head><meta name="fleetwork-version" content="1&#34;&gt;&lt;script&gt;">` + "\n" + `</head><body></body></html>`
	if w.Body.String() != want {
		t.Errorf("not escaped: %s", w.Body)
	}
	// Nothing may let a browser keep the page of another version.
	if w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("ETag") != "" || w.Header().Get("Last-Modified") != "" {
		t.Errorf("%v", w.Header())
	}
}

func TestHandler(t *testing.T) {
	for _, path := range []string{"/", "/index.html", "/sessions/7", "/history"} {
		w := get(path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Fleetwork") {
			t.Errorf("%s: %d", path, w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: Cache-Control %q", path, w.Header().Get("Cache-Control"))
		}
	}
	if w := get("/assets/missing-abc123.js"); w.Code != http.StatusNotFound {
		t.Errorf("missing asset: %d", w.Code)
	}
}
