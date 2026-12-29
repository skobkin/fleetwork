package frontend

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))

	return w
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
