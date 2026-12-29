package machinekey

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"fleetwork/internal/persistence/sqlite"
)

// Lookup finds the machine a key prefix belongs to; *sqlite.Store does.
type Lookup interface {
	MachineByKeyPrefix(ctx context.Context, prefix string) (sqlite.MachineKey, error)
}

// Config is what Require needs. Attach and Refuse come from the router, which
// this package can't import: the handlers that create keys are part of it.
type Config struct {
	Store  Lookup
	Clock  func() time.Time
	Attach func(ctx context.Context, machineID int64) context.Context
	Refuse func(w http.ResponseWriter, status int, detail string)

	PerSecond float64 // requests per machine
	Burst     int
}

const (
	unauthorized = "a valid machine key is required"
	bearer       = "Bearer"
)

// Require lets only requests with the current key of a machine pass, within
// the machine's rate. The key is looked up every time, so revocation is
// immediate. Every refused key gets the same answer.
func Require(cfg Config) func(http.Handler) http.Handler {
	limits := &limiters{rate: rate.Limit(cfg.PerSecond), burst: cfg.Burst, byMachine: map[int64]*rate.Limiter{}}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, hash, err := authenticate(r, cfg.Store)
			switch {
			case errors.Is(err, sqlite.ErrNotFound):
				w.Header().Set("WWW-Authenticate", bearer)
				cfg.Refuse(w, http.StatusUnauthorized, unauthorized)
			case err != nil:
				slog.ErrorContext(r.Context(), "look up machine key", "error", err)
				cfg.Refuse(w, http.StatusInternalServerError, "the key could not be checked")
			case !limits.allow(id, cfg.Clock()):
				w.Header().Set("Retry-After", "1")
				cfg.Refuse(w, http.StatusTooManyRequests, "too many requests")
			default:
				// The body is still to be read: writes check the key again.
				next.ServeHTTP(w, r.WithContext(sqlite.WithKey(cfg.Attach(r.Context(), id), hash)))
			}
		})
	}
}

// authenticate returns the machine and hash of the request's key, and
// sqlite.ErrNotFound for any key that is not a machine's.
func authenticate(r *http.Request, store Lookup) (id int64, hash [32]byte, err error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return 0, hash, sqlite.ErrNotFound
	}
	scheme, key, found := strings.Cut(headers[0], " ")
	if !found || !strings.EqualFold(scheme, bearer) {
		return 0, hash, sqlite.ErrNotFound
	}
	prefix, hash, ok := Split(key)
	if !ok {
		return 0, hash, sqlite.ErrNotFound
	}
	m, err := store.MachineByKeyPrefix(r.Context(), prefix)
	if err != nil {
		return 0, hash, err
	}
	if subtle.ConstantTimeCompare(hash[:], m.Hash[:]) != 1 {
		return 0, hash, sqlite.ErrNotFound
	}

	return m.ID, hash, nil
}

// limiters holds one token bucket per machine that has authenticated.
type limiters struct {
	rate  rate.Limit
	burst int

	mu        sync.Mutex
	byMachine map[int64]*rate.Limiter
}

func (l *limiters) allow(machineID int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limiter := l.byMachine[machineID]
	if limiter == nil {
		limiter = rate.NewLimiter(l.rate, l.burst)
		l.byMachine[machineID] = limiter
	}

	return limiter.AllowN(now, 1)
}
