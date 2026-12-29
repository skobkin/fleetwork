package ui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/clientip"
	"fleetwork/internal/contract"
)

const (
	maxLoginBody = 4 << 10
	// hashWait is how long a login waits for the hashing slot.
	hashWait = 5 * time.Second
)

func retryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(d.Seconds())))))
}

// readPassword takes the password from a JSON body of exactly one object.
func readPassword(w http.ResponseWriter, r *http.Request) (string, bool) {
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
		return "", false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody))
	dec.DisallowUnknownFields()
	var body contract.LoginRequest
	if dec.Decode(&body) != nil {
		return "", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}

	return body.Password, body.Password != ""
}

// Login is POST /api/v1/login.
func (a *Auth) Login() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.sameOrigin(r) {
			httpapi.WriteProblem(w, http.StatusForbidden, "the origin is not allowed")

			return
		}
		password, ok := readPassword(w, r)
		if !ok {
			httpapi.WriteProblem(w, http.StatusBadRequest, "send the password as JSON")

			return
		}

		client := clientip.Resolve(r, a.cfg.TrustedProxies)
		admitted, wait := a.limits.admit(addressKey(client), a.clock())
		if admitted == nil {
			retryAfter(w, wait)
			httpapi.WriteProblem(w, http.StatusTooManyRequests, "too many failed logins")

			return
		}
		a.mu.Lock()
		after := a.after
		a.mu.Unlock()
		select {
		case a.hashing <- struct{}{}:
		case <-after(hashWait):
			a.limits.forget(admitted)
			retryAfter(w, hashWait)
			httpapi.WriteProblem(w, http.StatusServiceUnavailable, "the server is busy, try again")

			return
		case <-r.Context().Done():
			a.limits.forget(admitted)

			return
		}
		if !a.check(password) {
			slog.Warn("failed login", "client", client)
			httpapi.WriteProblem(w, http.StatusUnauthorized, "wrong password")

			return
		}
		a.limits.succeed(admitted)

		// The browser's earlier session is of no use after this one.
		if old, ok := a.token(r); ok {
			if err := a.end(r.Context(), old); err != nil {
				internalError(w, "end the earlier UI session", err)

				return
			}
		}
		token, err := a.create(r.Context())
		if err != nil {
			internalError(w, "create a UI session", err)

			return
		}
		http.SetCookie(w, a.cookie(token, int(a.cfg.MaxAge/time.Second)))
		w.WriteHeader(http.StatusNoContent)
	})
}

// check verifies the password and frees the hashing slot the caller took.
func (a *Auth) check(password string) bool {
	defer func() { <-a.hashing }()

	return a.verify(password)
}

// Logout is POST /api/v1/logout, behind Require.
func (a *Auth) Logout() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hash, ok := r.Context().Value(sessionKey{}).([32]byte)
		if !ok {
			httpapi.WriteProblem(w, http.StatusUnauthorized, "sign in first")

			return
		}
		if err := a.end(r.Context(), hash); err != nil {
			internalError(w, "sign out", err)

			return
		}
		http.SetCookie(w, a.cookie("", -1))
		w.WriteHeader(http.StatusNoContent)
	})
}
