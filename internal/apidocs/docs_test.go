package apidocs_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/apidocs"
	"fleetwork/internal/oastest"
)

func TestDocs(t *testing.T) {
	pass := func(h http.Handler) http.Handler { return h }
	router := httpapi.NewRouter(httpapi.Deps{
		RequireUI: pass,
		Docs:      apidocs.Handler(),
		Frontend:  http.FileServerFS(os.DirFS("../../web/public")), // The page uses its icon.
	})
	spec := oastest.Load(t, apidocs.Document())
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))

		return w
	}

	page := get("/api/")
	spec.Check(t, "GET", "/api/", page.Code, page.Header(), page.Body.Bytes())
	csp := page.Header().Get("Content-Security-Policy")
	if page.Code != 200 || !strings.Contains(csp, "img-src 'self' data:") || !strings.Contains(csp, "default-src 'self'") ||
		!strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
		t.Errorf("page: %d %q", page.Code, csp)
	}
	body := page.Body.String()
	// An installed app has no back button of the browser.
	if !strings.Contains(body, `href="/">Back to Fleetwork</a>`) {
		t.Errorf("no way back: %s", body)
	}
	// No inline script or style, and nothing from elsewhere.
	if regexp.MustCompile(`<script(?: [^>]*)?>\s*[^<\s]|<style| style=| on\w+=|//`).MatchString(body) {
		t.Errorf("page: %s", body)
	}
	for _, m := range regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if w := get(m[1]); w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("%s: %d", m[1], w.Code)
		}
	}
	if w := get("/api/assets/start.js"); !strings.Contains(w.Body.String(), "validatorUrl: null") {
		t.Error("the start script lets the page call a validator")
	}
	for _, name := range []string{"LICENSE", "NOTICE"} {
		if w := get("/api/assets/" + name); w.Code != 200 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for _, name := range []string{"index.html", "nothing", "swagger/start.js", "%2e%2e/openapi.yaml", ""} {
		if w := get("/api/assets/" + name); w.Code == 200 {
			t.Errorf("served %q", name)
		}
	}

	doc := get("/api/v1/openapi.yaml")
	spec.Check(t, "GET", "/api/v1/openapi.yaml", doc.Code, doc.Header(), doc.Body.Bytes())
	if doc.Body.String() != string(apidocs.Document()) {
		t.Error("another document")
	}
}
