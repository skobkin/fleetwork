package ui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/netip"
	"slices"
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

// checkProxy warns, once, about a proxy that is not listed: everybody behind
// it then shares its address and so one login limit.
func (a *Auth) checkProxy(r *http.Request) {
	if r.Header.Get("X-Forwarded-For") == "" {
		return
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return
	}
	address := peer.Addr().Unmap().WithZone("")
	if !slices.ContainsFunc(a.cfg.TrustedProxies, func(p netip.Prefix) bool { return p.Contains(address) }) {
		a.untrusted.Do(func() {
			slog.Warn("X-Forwarded-For from an untrusted peer is ignored; list a reverse proxy in FW_TRUSTED_PROXIES",
				"peer", address)
		})
	}
}

// admit counts the attempt against the device, or else, also when the device's
// own limit is used up, against the address like any unknown device's: a
// stolen device cookie must not be able to lock its browser out.
func (a *Auth) admit(device [32]byte, address netip.Prefix) (origin, *attempt, time.Duration) {
	now := a.clock()
	var deviceWait time.Duration
	if from := (origin{device: device}); from.known() {
		admitted, wait := a.limits.admit(from, now)
		if admitted != nil {
			return from, admitted, 0
		}
		deviceWait = wait
	}
	from := origin{address: address}
	admitted, wait := a.limits.admit(from, now)
	// Whichever frees first lets the client in again.
	if admitted == nil && deviceWait > 0 {
		wait = min(wait, deviceWait)
	}

	return from, admitted, wait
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

		a.checkProxy(r)
		client := clientip.Resolve(r, a.cfg.TrustedProxies)
		device, err := a.device(r)
		if err != nil {
			internalError(w, "look up the device", err)

			return
		}
		from, admitted, wait := a.admit(device, addressKey(client))
		if admitted == nil {
			retryAfter(w, wait)
			httpapi.WriteProblem(w, http.StatusTooManyRequests, "too many failed logins")

			return
		}
		a.mu.Lock()
		after := a.after
		a.mu.Unlock()
		if !a.hashing.acquire(from.known(), after(hashWait), r.Context().Done()) {
			a.limits.forget(admitted)
			if r.Context().Err() == nil {
				retryAfter(w, hashWait)
				httpapi.WriteProblem(w, http.StatusServiceUnavailable, "the server is busy, try again")
			}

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
		deviceToken, err := a.remember(r.Context(), r, device)
		if err != nil {
			internalError(w, "remember the device", err)

			return
		}
		token, err := a.create(r.Context())
		if err != nil {
			internalError(w, "create a UI session", err)

			return
		}
		http.SetCookie(w, a.cookie(sessionCookie, token, int(a.cfg.MaxAge/time.Second)))
		http.SetCookie(w, a.cookie(deviceCookie, deviceToken, int(deviceAge/time.Second)))
		w.WriteHeader(http.StatusNoContent)
	})
}

// check verifies the password and frees the hashing slot the caller took.
func (a *Auth) check(password string) bool {
	defer a.hashing.release()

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
		http.SetCookie(w, a.cookie(sessionCookie, "", -1))
		w.WriteHeader(http.StatusNoContent)
	})
}
