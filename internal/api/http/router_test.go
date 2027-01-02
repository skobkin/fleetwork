package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func mark(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-Handler", name) })
}

// guard records which authentication a request went through.
func guard(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Auth", name)
			next.ServeHTTP(w, r)
		})
	}
}

func full() Deps {
	return Deps{
		RequireUI: guard("ui"), RequireReader: guard("reader"), RequireMachine: guard("machine"),
		Login: mark("login"), Logout: mark("logout"), API: mark("api"), WS: mark("ws"),
		Hooks: mark("hooks"), MCP: mark("mcp"), Docs: mark("docs"), Frontend: mark("frontend"),
	}
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	h.ServeHTTP(w, httptest.NewRequest(method, path, reader))

	return w
}

var table = []struct{ method, path, handler, auth string }{
	{"POST", "/hooks/v1/event", "hooks", "machine"},
	{"POST", "/mcp", "mcp", "machine"},
	{"POST", "/api/v1/login", "login", ""},
	{"POST", "/api/v1/logout", "logout", "ui"},
	{"GET", "/api/v1/me", "api", "reader"},
	{"GET", "/api/v1/sessions", "api", "reader"},
	{"GET", "/api/v1/sessions/{id}", "api", "reader"},
	{"GET", "/api/v1/machines", "api", "ui"},
	{"POST", "/api/v1/machines", "api", "ui"},
	{"DELETE", "/api/v1/machines/{id}", "api", "ui"},
	{"POST", "/api/v1/machines/{id}/key", "api", "ui"},
	{"DELETE", "/api/v1/machines/{id}/key", "api", "ui"},
	{"GET", "/api/v1/ws", "ws", "reader"},
	{"GET", "/api/v1/tokens", "api", "ui"},
	{"POST", "/api/v1/tokens", "api", "ui"},
	{"DELETE", "/api/v1/tokens/{id}", "api", "ui"},
	{"GET", "/api/", "docs", "ui"},
	{"GET", "/api/v1/openapi.yaml", "docs", "ui"},
	{"GET", "/healthz", "", ""},
}

func concrete(path string) string { return strings.ReplaceAll(path, "{id}", "7") }

func TestRoutes(t *testing.T) {
	h := NewRouter(full())
	for _, r := range table {
		w := do(h, r.method, concrete(r.path), "")
		if w.Code != http.StatusOK || w.Header().Get("X-Handler") != r.handler || w.Header().Get("X-Auth") != r.auth {
			t.Errorf("%s %s: %d %q %q", r.method, r.path, w.Code, w.Header().Get("X-Handler"), w.Header().Get("X-Auth"))
		}
	}
	if w := do(h, "GET", "/api/assets/swagger-ui.css", ""); w.Header().Get("X-Handler") != "docs" || w.Header().Get("X-Auth") != "ui" {
		t.Errorf("docs assets: %d %v", w.Code, w.Header())
	}
	for _, path := range []string{"/", "/history", "/sessions/4", "/assets/app.js"} {
		if w := do(h, "GET", path, ""); w.Header().Get("X-Handler") != "frontend" || w.Header().Get("X-Auth") != "" {
			t.Errorf("GET %s: %d %v", path, w.Code, w.Header())
		}
	}
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/v1/nothing", 404},
		{"PUT", "/api/v1/me", 404},
		{"GET", "/hooks/v1/event", 404},
		{"GET", "/hooks/other", 404},
		{"GET", "/mcp", 405},
		{"DELETE", "/mcp", 405},
		{"GET", "/mcp/x", 404},
		{"POST", "/history", 405},
	} {
		w := do(h, c.method, c.path, "")
		if w.Code != c.status || w.Header().Get("X-Handler") != "" || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s %s: %d %v", c.method, c.path, w.Code, w.Header())
		}
	}
}

func TestNilHandlers(t *testing.T) {
	// Without authentication middleware a protected route stays closed.
	open := full()
	open.RequireUI, open.RequireReader, open.RequireMachine = nil, nil, nil
	empty := NewRouter(Deps{RequireUI: guard("ui"), RequireReader: guard("reader"), RequireMachine: guard("machine")})
	for _, r := range table {
		if r.path == "/healthz" {
			continue
		}
		if w := do(empty, r.method, concrete(r.path), ""); w.Code != http.StatusNotImplemented {
			t.Errorf("nil handler %s %s: %d", r.method, r.path, w.Code)
		}
		if w := do(NewRouter(open), r.method, concrete(r.path), ""); r.auth != "" && (w.Code != 501 || w.Header().Get("X-Handler") != "") {
			t.Errorf("nil middleware %s %s: %d", r.method, r.path, w.Code)
		}
	}
	if w := do(empty, "GET", "/", ""); w.Code != http.StatusNotImplemented {
		t.Errorf("nil frontend: %d", w.Code)
	}
	if w := do(NewRouter(Deps{}), "GET", "/healthz", ""); w.Code != 200 || w.Body.String() != "ok" {
		t.Errorf("healthz: %d %q", w.Code, w.Body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := NewRouter(full())
	for _, path := range []string{"/", "/api/v1/me", "/healthz", "/api/v1/nothing"} {
		w := do(h, "GET", path, "")
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") ||
			strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "same-origin" {
			t.Errorf("%s: %v", path, w.Header())
		}
		if strings.HasPrefix(path, "/api/") && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", path, w.Header().Get("Cache-Control"))
		}
	}
}

func TestBodyLimit(t *testing.T) {
	var read int
	var readErr error
	d := full()
	d.Hooks = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body []byte
		body, readErr = io.ReadAll(r.Body)
		read = len(body)
	})
	h := NewRouter(d)
	if do(h, "POST", "/hooks/v1/event", strings.Repeat("a", 256<<10)); read != 256<<10 || readErr != nil {
		t.Errorf("at the limit: %d %v", read, readErr)
	}
	if w := do(h, "POST", "/hooks/v1/event", strings.Repeat("a", 256<<10+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("declared length over the limit: %d", w.Code)
	}
	// A body of unknown length is cut off while reading.
	r := httptest.NewRequest("POST", "/hooks/v1/event", io.MultiReader(strings.NewReader(strings.Repeat("a", 256<<10+1))))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if readErr == nil || read > 256<<10 {
		t.Errorf("chunked: %d %v", read, readErr)
	}
}

func TestProblem(t *testing.T) {
	w := httptest.NewRecorder()
	WriteProblem(w, http.StatusTooManyRequests, "slow down")
	var p map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if w.Code != 429 || p["type"] != "about:blank" || p["title"] != "Too Many Requests" || p["status"] != float64(429) ||
		p["detail"] != "slow down" || w.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("%d %v %v", w.Code, w.Header(), p)
	}
}

func TestMachineContext(t *testing.T) {
	if _, ok := MachineFrom(context.Background()); ok {
		t.Error("machine without authentication")
	}
	if id, ok := MachineFrom(WithMachine(context.Background(), 4)); !ok || id != 4 {
		t.Errorf("%d %v", id, ok)
	}
}

func TestAPITokenContext(t *testing.T) {
	if _, ok := APITokenFrom(WithMachine(context.Background(), 4)); ok {
		t.Error("a machine taken for an app")
	}
	if id, ok := APITokenFrom(WithAPIToken(context.Background(), 5)); !ok || id != 5 {
		t.Errorf("%d %v", id, ok)
	}
}

func TestOpenAPIMatchesRouter(t *testing.T) {
	data, err := os.ReadFile("../../apidocs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Security []map[string][]string `yaml:"security"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var documented []string
	for path, operations := range doc.Paths {
		for method := range operations {
			if method != "parameters" {
				documented = append(documented, strings.ToUpper(method)+" "+path)
			}
		}
	}
	var routed []string
	for _, r := range routes {
		// Swagger UI's static files are part of the documentation page.
		if r.pattern != docsAssets {
			routed = append(routed, strings.TrimSuffix(r.pattern, "{$}"))
		}
	}
	slices.Sort(documented)
	slices.Sort(routed)
	if !slices.Equal(documented, routed) {
		t.Errorf("document:\n%v\nrouter:\n%v", documented, routed)
	}
	// What a route accepts is what its operation says.
	schemes := map[access]string{public: "", user: "session", reader: "apiToken session", machine: "machineKey"}
	for _, r := range routes {
		method, path, _ := strings.Cut(strings.TrimSuffix(r.pattern, "{$}"), " ")
		if r.pattern == docsAssets {
			continue
		}
		var accepted []string
		for _, requirement := range doc.Paths[path][strings.ToLower(method)].Security {
			for scheme := range requirement {
				accepted = append(accepted, scheme)
			}
		}
		slices.Sort(accepted)
		if got := strings.Join(accepted, " "); got != schemes[r.access] {
			t.Errorf("%s: the document accepts %q, the router %q", r.pattern, got, schemes[r.access])
		}
	}
}

func TestHealthCheck(t *testing.T) {
	var broken error
	d := full()
	d.Healthy = func(context.Context) error { return broken }
	h := NewRouter(d)
	if w := do(h, "GET", "/healthz", ""); w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Errorf("healthy: %d %q", w.Code, w.Body)
	}
	broken = errors.New("disk at /secret/place failed")
	w := do(h, "GET", "/healthz", "")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Content-Type") != "application/problem+json" ||
		strings.Contains(w.Body.String(), "secret") {
		t.Errorf("unhealthy: %d %v %q", w.Code, w.Header(), w.Body)
	}
}

func TestHealthCheckIsBounded(t *testing.T) {
	var left time.Duration
	d := full()
	d.Healthy = func(ctx context.Context) error {
		if deadline, ok := ctx.Deadline(); ok {
			left = time.Until(deadline)
		}

		return nil
	}
	do(NewRouter(d), "GET", "/healthz", "")
	// The image's health check gives up after 5 s.
	if left <= 0 || left > 3*time.Second {
		t.Errorf("limit %v", left)
	}
}

func TestHSTS(t *testing.T) {
	for _, https := range []bool{true, false} {
		d := full()
		d.HTTPS = https
		want := ""
		if https {
			want = "max-age=31536000"
		}
		for _, path := range []string{"/", "/api/v1/me", "/healthz", "/api/v1/nothing"} {
			if got := do(NewRouter(d), "GET", path, "").Header().Get("Strict-Transport-Security"); got != want {
				t.Errorf("https %v %s: %q", https, path, got)
			}
		}
	}
}
