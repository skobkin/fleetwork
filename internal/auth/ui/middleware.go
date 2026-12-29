package ui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	httpapi "fleetwork/internal/api/http"
)

// webSocketPath is read-only in name, but a foreign page must not open it.
const webSocketPath = "/api/v1/ws"

type sessionKey struct{}

// secure reports whether the interface is served over https. Plain http is
// only allowed on a loopback address, where browsers refuse secure cookies.
func (a *Auth) secure() bool { return !strings.HasPrefix(a.cfg.PublicURL, "http://") }

// The cookies, before the prefix a secure one gets.
const (
	sessionCookie = "fleetwork"
	deviceCookie  = "fleetwork-device"
)

func (a *Auth) cookie(name, value string, maxAge int) *http.Cookie {
	if a.secure() {
		name = "__Host-" + name
	}

	return &http.Cookie{ //nolint:gosec // Secure is off only for loopback http.
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		Secure: a.secure(), HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}
}

// cookieToken returns the request's token in the named cookie and its hash, if
// it has one of the right form.
func (a *Auth) cookieToken(r *http.Request, name string) (token string, hash [32]byte, ok bool) {
	c, err := r.Cookie(a.cookie(name, "", 0).Name)
	if err != nil {
		return "", hash, false
	}
	if raw, err := base64.RawURLEncoding.Strict().DecodeString(c.Value); err != nil || len(raw) != tokenBytes {
		return "", hash, false
	}

	return c.Value, sha256.Sum256([]byte(c.Value)), true
}

// token returns the hash of the request's session token.
func (a *Auth) token(r *http.Request) ([32]byte, bool) {
	_, hash, ok := a.cookieToken(r, sessionCookie)

	return hash, ok
}

// sameOrigin reports whether the request names the interface as its origin.
func (a *Auth) sameOrigin(r *http.Request) bool {
	origin := r.Header.Values("Origin")

	return len(origin) == 1 && origin[0] == a.cfg.PublicURL
}

func needsOrigin(r *http.Request) bool {
	return (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		r.URL.Path == webSocketPath || r.Header.Get("Upgrade") != ""
}

// Require lets only signed-in requests through. Requests that change something
// and the WebSocket must also come from the interface's own origin.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if needsOrigin(r) && !a.sameOrigin(r) {
			httpapi.WriteProblem(w, http.StatusForbidden, "the origin is not allowed")

			return
		}
		hash, ok := a.token(r)
		err := errNoSession
		if ok {
			err = a.use(r.Context(), hash)
		}
		switch {
		case errors.Is(err, errNoSession):
			httpapi.WriteProblem(w, http.StatusUnauthorized, "sign in first")
		case err != nil:
			internalError(w, "check the UI session", err)
		default:
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, hash)))
		}
	})
}

// use checks a session and records that it was used.
func (a *Auth) use(ctx context.Context, hash [32]byte) error {
	s, err := a.lookup(ctx, hash)
	if err != nil {
		return err
	}
	if now := a.clock(); now.Sub(s.LastSeenAt) >= touchAfter {
		return a.store.TouchUISession(ctx, hash, now)
	}

	return nil
}

// WatchRequest is Watch for the connection of a request that passed Require.
// Until the request's context ends, the connection counts as use of the
// session. For any other request the channel is closed already.
func (a *Auth) WatchRequest(r *http.Request) <-chan struct{} {
	hash, ok := r.Context().Value(sessionKey{}).([32]byte)
	if !ok {
		done := make(chan struct{})
		close(done)

		return done
	}

	done := a.watch(hash)
	a.mu.Lock()
	a.open[hash]++
	a.mu.Unlock()
	context.AfterFunc(r.Context(), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.open[hash]--; a.open[hash] == 0 {
			delete(a.open, hash)
		}
	})

	return done
}

func internalError(w http.ResponseWriter, action string, err error) {
	slog.Error("cannot "+action, "error", err)
	httpapi.WriteProblem(w, http.StatusInternalServerError, "internal error")
}
