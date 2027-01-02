// Package httpapi routes HTTP requests and holds what all handlers share. The
// handlers themselves are passed in.
package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
)

// Deps are the handlers and authentication of the routes. A nil handler answers
// 501, and so does a protected route whose authentication is nil.
type Deps struct {
	RequireUI func(http.Handler) http.Handler
	// RequireReader guards what apps may read: it lets in an API token, and
	// otherwise asks for what RequireUI asks.
	RequireReader  func(http.Handler) http.Handler
	RequireMachine func(http.Handler) http.Handler

	Login    http.Handler
	Logout   http.Handler
	API      http.Handler // the REST endpoints under /api/v1
	WS       http.Handler
	Hooks    http.Handler
	MCP      http.Handler
	Docs     http.Handler // Swagger UI and the OpenAPI document
	Frontend http.Handler

	// Healthy reports whether the server can do its work; nil means it can.
	Healthy func(context.Context) error

	// HTTPS says that the public URL is https: browsers are then told to use
	// nothing else.
	HTTPS bool
}

type access int

const (
	public access = iota
	user
	reader // the user, or an app with an API token
	machine
)

// docsAssets are the static files of Swagger UI, the only route that is not in
// the OpenAPI document.
const docsAssets = "GET /api/assets/{file...}"

var routes = []struct {
	pattern string
	access  access
	handler func(Deps) http.Handler
}{
	{"GET /healthz", public, func(d Deps) http.Handler { return healthz(d.Healthy) }},
	{"POST /hooks/v1/event", machine, func(d Deps) http.Handler { return d.Hooks }},
	{"POST /mcp", machine, func(d Deps) http.Handler { return d.MCP }},
	{"POST /api/v1/login", public, func(d Deps) http.Handler { return d.Login }},
	{"POST /api/v1/logout", user, func(d Deps) http.Handler { return d.Logout }},
	{"GET /api/v1/me", reader, func(d Deps) http.Handler { return d.API }},
	{"GET /api/v1/sessions", reader, func(d Deps) http.Handler { return d.API }},
	{"GET /api/v1/sessions/{id}", reader, func(d Deps) http.Handler { return d.API }},
	{"GET /api/v1/machines", user, func(d Deps) http.Handler { return d.API }},
	{"POST /api/v1/machines", user, func(d Deps) http.Handler { return d.API }},
	{"POST /api/v1/machines/{id}/key", user, func(d Deps) http.Handler { return d.API }},
	{"DELETE /api/v1/machines/{id}/key", user, func(d Deps) http.Handler { return d.API }},
	{"DELETE /api/v1/machines/{id}", user, func(d Deps) http.Handler { return d.API }},
	{"GET /api/v1/ws", reader, func(d Deps) http.Handler { return d.WS }},
	{"GET /api/v1/tokens", user, func(d Deps) http.Handler { return d.API }},
	{"POST /api/v1/tokens", user, func(d Deps) http.Handler { return d.API }},
	{"DELETE /api/v1/tokens/{id}", user, func(d Deps) http.Handler { return d.API }},
	{"GET /api/{$}", user, func(d Deps) http.Handler { return d.Docs }},
	{"GET /api/v1/openapi.yaml", user, func(d Deps) http.Handler { return d.Docs }},
	{docsAssets, user, func(d Deps) http.Handler { return d.Docs }},
}

// NewRouter builds the server's handler.
func NewRouter(d Deps) http.Handler {
	mux := http.NewServeMux()
	for _, r := range routes {
		h := orNotImplemented(r.handler(d))
		var require func(http.Handler) http.Handler
		switch r.access {
		case user:
			require = d.RequireUI
		case reader:
			require = d.RequireReader
		case machine:
			require = d.RequireMachine
		}
		switch {
		case r.access == public:
		case require == nil:
			h = orNotImplemented(nil)
		default:
			h = require(h)
		}
		mux.Handle(r.pattern, h)
	}
	// A stateless MCP server has nothing to stream or delete.
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		WriteProblem(w, http.StatusMethodNotAllowed, "only POST is supported")
	})
	mux.Handle("/", fallback(orNotImplemented(d.Frontend)))

	return securityHeaders(d.HTTPS, limitBody(mux))
}

// fallback gives the frontend every other page, but never answers for the API.
func fallback(frontend http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case isAPI(r.URL.Path):
			WriteProblem(w, http.StatusNotFound, "no such endpoint")
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			w.Header().Set("Allow", "GET, HEAD")
			WriteProblem(w, http.StatusMethodNotAllowed, "only GET is supported")
		default:
			frontend.ServeHTTP(w, r)
		}
	})
}

func isAPI(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/hooks/") ||
		strings.HasPrefix(path, "/mcp/")
}

func orNotImplemented(h http.Handler) http.Handler {
	if h != nil {
		return h
	}

	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		WriteProblem(w, http.StatusNotImplemented, "not available")
	})
}

// healthz needs no login, so its answer tells nothing about a failure.
func healthz(healthy func(context.Context) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy != nil {
			ctx, cancel := context.WithTimeout(r.Context(), HealthTimeout)
			defer cancel()
			if err := healthy(ctx); err != nil {
				WriteProblem(w, http.StatusServiceUnavailable, "the database is not available")

				return
			}
		}
		_, _ = io.WriteString(w, "ok")
	})
}

// securityHeaders sets the headers of every response. A handler may replace
// them, as the documentation page does to allow data: images.
func securityHeaders(https bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if https {
			// One year. Other names of the domain are none of our business.
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if isAPI(r.URL.Path) || r.URL.Path == "/mcp" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

type machineKey struct{}

// WithMachine records which machine authenticated the request.
func WithMachine(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, machineKey{}, id)
}

// MachineFrom returns the machine that authenticated the request.
func MachineFrom(ctx context.Context) (id int64, ok bool) {
	id, ok = ctx.Value(machineKey{}).(int64)

	return id, ok
}

type apiTokenKey struct{}

// WithAPIToken records which API token authenticated the request.
func WithAPIToken(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, apiTokenKey{}, id)
}

// APITokenFrom returns the API token that authenticated the request.
func APITokenFrom(ctx context.Context) (id int64, ok bool) {
	id, ok = ctx.Value(apiTokenKey{}).(int64)

	return id, ok
}
