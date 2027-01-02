// Package apitoken creates and checks the tokens apps read the API with.
package apitoken

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/auth/bearer"
	"fleetwork/internal/persistence/sqlite"
)

const (
	scheme = "fwa_"
	// touchAfter spares a write on every request.
	touchAfter = time.Minute
	// watchInterval is how soon a token revoked from the command line closes
	// its sockets.
	watchInterval = 30 * time.Second
	storeTimeout  = 5 * time.Second
)

// Generate creates a token. prefix finds the stored hash; only the two are kept.
func Generate() (token, prefix string, hash [32]byte, err error) { return bearer.Generate(scheme) }

// Store is what the tokens' check keeps in the database; *sqlite.Store does.
type Store interface {
	APITokenByPrefix(ctx context.Context, prefix string) (sqlite.APITokenKey, error)
	TouchAPIToken(ctx context.Context, id int64, now time.Time) error
	DeleteAPIToken(ctx context.Context, id int64) error
}

// Auth lets apps in with their tokens and closes the connections of the revoked
// ones.
type Auth struct {
	store  Store
	clock  func() time.Time
	limits *bearer.Limiter

	// ctx ends the watching when Close is called.
	ctx      context.Context
	stop     context.CancelFunc
	watching sync.WaitGroup

	mu    sync.Mutex
	after func(time.Duration) <-chan time.Time
	// watches holds the channel of every watched connection by its token.
	watches map[int64]map[chan struct{}]struct{}

	usedMu sync.Mutex
	used   map[int64]time.Time // when a use was last written, or tried
}

// New returns the check of the tokens in store.
func New(store Store, clock func() time.Time) *Auth {
	ctx, stop := context.WithCancel(context.Background())

	return &Auth{
		store: store, clock: clock, limits: bearer.NewLimiter(httpapi.RatePerSecond, httpapi.RateBurst),
		ctx: ctx, stop: stop, after: time.After,
		watches: map[int64]map[chan struct{}]struct{}{}, used: map[int64]time.Time{},
	}
}

// identity is what of a request's token is needed to check it again.
type identity struct {
	id     int64
	prefix string
	hash   [32]byte
}

type identityKey struct{}

// Or returns the middleware of the routes that apps may read. A request that
// brings a token is let in or refused by the token alone, whatever else it
// brings; any other goes through cookie.
func (a *Auth) Or(cookie func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		signedIn := cookie(next)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearer.FromHeader(r.Header)
			if !ok || !strings.HasPrefix(token, scheme) {
				signedIn.ServeHTTP(w, r)

				return
			}
			a.serve(w, r, token, next)
		})
	}
}

func (a *Auth) serve(w http.ResponseWriter, r *http.Request, token string, next http.Handler) {
	ctx, cancel := context.WithTimeout(r.Context(), storeTimeout)
	defer cancel()
	found, err := a.find(ctx, token)
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		w.Header().Set("WWW-Authenticate", bearer.Challenge)
		httpapi.WriteProblem(w, http.StatusUnauthorized, "a valid API token is required")
	case err != nil:
		slog.ErrorContext(r.Context(), "look up API token", "error", err)
		httpapi.WriteProblem(w, http.StatusInternalServerError, "the token could not be checked")
	case !a.limits.Allow(found.ID, a.clock()):
		w.Header().Set("Retry-After", "1")
		httpapi.WriteProblem(w, http.StatusTooManyRequests, "too many requests")
	default:
		// The use counts also if the app hangs up now.
		record, done := context.WithTimeout(context.WithoutCancel(r.Context()), storeTimeout)
		defer done()
		a.use(record, found.ID, found.LastUsedAt)
		of := identity{id: found.ID, prefix: found.Prefix, hash: found.Hash}
		next.ServeHTTP(w, r.WithContext(context.WithValue(
			httpapi.WithAPIToken(r.Context(), found.ID), identityKey{}, of)))
	}
}

// find returns the stored token of a secret, and sqlite.ErrNotFound for any
// that is not one.
func (a *Auth) find(ctx context.Context, token string) (sqlite.APITokenKey, error) {
	prefix, hash, ok := bearer.Split(scheme, token)
	if !ok {
		return sqlite.APITokenKey{}, sqlite.ErrNotFound
	}
	found, err := a.store.APITokenByPrefix(ctx, prefix)
	if err != nil {
		return sqlite.APITokenKey{}, err
	}
	if subtle.ConstantTimeCompare(hash[:], found.Hash[:]) != 1 {
		return sqlite.APITokenKey{}, sqlite.ErrNotFound
	}

	return found, nil
}

// use records that a token was used, at most once in touchAfter, also if that
// fails: the request is served all the same.
func (a *Auth) use(ctx context.Context, id int64, last *time.Time) {
	now := a.clock()
	if last != nil && now.Sub(*last) < touchAfter {
		return
	}
	a.usedMu.Lock()
	tried, ok := a.used[id]
	due := !ok || now.Sub(tried) >= touchAfter
	if due {
		a.used[id] = now
	}
	a.usedMu.Unlock()
	if !due {
		return
	}
	if err := a.store.TouchAPIToken(ctx, id, now); err != nil {
		slog.Error("cannot record the use of an API token", "token", id, "error", err)
	}
}

// Revoke deletes a token and closes its connections.
func (a *Auth) Revoke(ctx context.Context, id int64) error {
	if err := a.store.DeleteAPIToken(ctx, id); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for done := range a.watches[id] {
		close(done)
	}
	delete(a.watches, id)

	return nil
}

// WatchRequest returns a channel that is closed when the token of a request that
// passed Or is revoked, and only then: a failing database or a shutdown leaves it
// open. Until the request's context ends, the connection counts as use of the
// token. For any other request the channel is closed already.
func (a *Auth) WatchRequest(r *http.Request) <-chan struct{} {
	done := make(chan struct{})
	of, ok := r.Context().Value(identityKey{}).(identity)
	if !ok {
		close(done)

		return done
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		return done
	}
	// Checking under the lock means a revocation either is seen here or closes
	// the channel afterwards.
	if a.gone(of, false) {
		close(done)

		return done
	}
	if a.watches[of.id] == nil {
		a.watches[of.id] = map[chan struct{}]struct{}{}
	}
	a.watches[of.id][done] = struct{}{}
	ctx := r.Context()
	a.watching.Go(func() { a.follow(ctx, of, done) })

	return done
}

// follow checks a watched connection's token until the request ends.
func (a *Auth) follow(request context.Context, of identity, done chan struct{}) {
	defer a.forget(of.id, done)
	for {
		a.mu.Lock()
		after := a.after
		a.mu.Unlock()
		select {
		case <-done:
			return
		case <-request.Done():
			return
		case <-a.ctx.Done():
			return
		case <-after(watchInterval):
		}
		if a.gone(of, true) {
			a.mu.Lock()
			if _, ok := a.watches[of.id][done]; ok {
				close(done)
				delete(a.watches[of.id], done)
			}
			a.mu.Unlock()

			return
		}
	}
}

// gone reports whether the store says that the token does not exist any more,
// and records its use if it does. Anything else that goes wrong, a panic too, is
// logged and says nothing about the token. The panic's value is left out of the
// log, as it may quote what a user sent.
func (a *Auth) gone(of identity, used bool) (gone bool) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("checking an API token panicked", "token", of.id, "type", fmt.Sprintf("%T", p),
				"stack", string(debug.Stack()))
		}
	}()
	ctx, cancel := context.WithTimeout(a.ctx, storeTimeout)
	defer cancel()
	found, err := a.store.APITokenByPrefix(ctx, of.prefix)
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		return true
	case err != nil:
		if a.ctx.Err() == nil {
			slog.Error("cannot check an API token", "token", of.id, "error", err)
		}

		return false
	case found.ID != of.id || subtle.ConstantTimeCompare(found.Hash[:], of.hash[:]) != 1:
		return true
	}
	if used {
		a.use(ctx, found.ID, found.LastUsedAt)
	}

	return false
}

// forget drops the watch of an ended connection.
func (a *Auth) forget(id int64, done chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.watches[id], done)
	if len(a.watches[id]) == 0 {
		delete(a.watches, id)
	}
}

// Close stops the watching and waits for it. It closes no channel: a shutdown
// is no revocation.
func (a *Auth) Close() {
	// Before the lock: this cuts short a check that holds it.
	a.stop()
	// A watch added just now is waited for too; none is added after this.
	a.mu.Lock()
	a.mu.Unlock() //nolint:staticcheck // Only waits for the holder.
	a.watching.Wait()
}
