package ui

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"time"

	"fleetwork/internal/persistence/sqlite"
)

// A device is a browser that has signed in before. Its cookie gives it a login
// limit of its own; it never replaces the password.
const (
	deviceAge  = 365 * 24 * time.Hour
	maxDevices = 20
)

// device returns the hash of the request's device token, or zero if it does
// not name a known device.
func (a *Auth) device(r *http.Request) ([32]byte, error) {
	token, hash, ok := a.cookieToken(r, deviceCookie)
	if !ok || token == "" {
		return [32]byte{}, nil
	}
	d, err := a.store.UIDevice(r.Context(), hash)
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		return [32]byte{}, nil
	case err != nil:
		return [32]byte{}, err
	case d.Fingerprint != a.cfg.PasswordHash.Fingerprint() || a.clock().Sub(d.LastUsedAt) >= deviceAge:
		return [32]byte{}, nil
	}

	return hash, nil
}

// remember records the device of a successful login and returns its token: the
// one it has, or a new one.
func (a *Auth) remember(ctx context.Context, r *http.Request, known [32]byte) (string, error) {
	token, hash, ok := a.cookieToken(r, deviceCookie)
	if !ok || hash != known {
		var err error
		if token, err = newToken(); err != nil {
			return "", err
		}
		hash = sha256.Sum256([]byte(token))
	}

	return token, a.store.SaveUIDevice(ctx, hash, a.cfg.PasswordHash.Fingerprint(), a.clock(), maxDevices)
}
