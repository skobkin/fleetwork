package ui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"fleetwork/internal/persistence/sqlite"
)

const (
	tokenBytes = 32
	// touchAfter spares a write on every request.
	touchAfter = time.Minute
	// watchInterval is how soon an expired session closes its sockets.
	watchInterval = 30 * time.Second
	storeTimeout  = 5 * time.Second
)

// errNoSession means that the token does not belong to a live session.
var errNoSession = errors.New("no such session")

// Store is what authentication keeps in the database.
type Store interface {
	CreateUISession(ctx context.Context, tokenHash [32]byte, fingerprint string, now time.Time) error
	UISession(ctx context.Context, tokenHash [32]byte) (sqlite.UISession, error)
	TouchUISession(ctx context.Context, tokenHash [32]byte, now time.Time) error
	DeleteUISession(ctx context.Context, tokenHash [32]byte) error
	DeleteUISessionsExceptFingerprint(ctx context.Context, fingerprint string) (int64, error)
	DeleteExpiredUISessions(ctx context.Context, seenBy, createdBy time.Time) (int64, error)
	UIDevice(ctx context.Context, tokenHash [32]byte) (sqlite.UIDevice, error)
	SaveUIDevice(ctx context.Context, tokenHash [32]byte, fingerprint string, now time.Time, keep int) error
	DeleteUIDevicesExceptFingerprint(ctx context.Context, fingerprint string) error
	DeleteUIDevicesUsedBy(ctx context.Context, usedBy time.Time) error
}

// Config is what authentication needs from the server's settings.
type Config struct {
	PasswordHash   Hash
	PublicURL      string // the normalised origin of the web interface
	TrustedProxies []netip.Prefix
	IdleTimeout    time.Duration
	MaxAge         time.Duration
}

// Auth signs the user in and out and guards the web interface.
type Auth struct {
	store   Store
	cfg     Config
	clock   func() time.Time
	verify  func(password string) bool
	limits  limiter
	hashing slot
	// untrusted warns once that the client addresses are a proxy's.
	untrusted sync.Once

	mu       sync.Mutex
	after    func(time.Duration) <-chan time.Time
	watchers map[[32]byte]chan struct{}
	open     map[[32]byte]int // connections of a session
	closed   bool
}

// New returns the authentication and removes the sessions created under
// another password.
func New(ctx context.Context, store Store, cfg Config, clock func() time.Time) (*Auth, error) {
	switch {
	case cfg.PasswordHash.Fingerprint() == "":
		return nil, errors.New("authentication needs a password hash")
	case !strings.HasPrefix(cfg.PublicURL, "https://") && !strings.HasPrefix(cfg.PublicURL, "http://"):
		return nil, errors.New("authentication needs the public URL")
	case cfg.IdleTimeout <= 0 || cfg.MaxAge <= 0:
		return nil, errors.New("authentication needs positive session lifetimes")
	}
	if _, err := store.DeleteUISessionsExceptFingerprint(ctx, cfg.PasswordHash.Fingerprint()); err != nil {
		return nil, fmt.Errorf("remove old UI sessions: %w", err)
	}
	if err := store.DeleteUIDevicesExceptFingerprint(ctx, cfg.PasswordHash.Fingerprint()); err != nil {
		return nil, fmt.Errorf("remove old devices: %w", err)
	}

	return &Auth{
		store: store, cfg: cfg, clock: clock, verify: cfg.PasswordHash.Verify,
		after: time.After, watchers: map[[32]byte]chan struct{}{}, open: map[[32]byte]int{},
	}, nil
}

// Cleanup deletes expired sessions and devices and returns how many sessions.
// Run it now and then; what has expired is refused whether it was deleted or
// not.
func (a *Auth) Cleanup(ctx context.Context) (int64, error) {
	now := a.clock()

	if err := a.store.DeleteUIDevicesUsedBy(ctx, now.Add(-deviceAge)); err != nil {
		return 0, err
	}

	return a.store.DeleteExpiredUISessions(ctx, now.Add(-a.cfg.IdleTimeout), now.Add(-a.cfg.MaxAge))
}

// create stores a new session and returns its token.
func (a *Auth) create(ctx context.Context) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	err = a.store.CreateUISession(ctx, sha256.Sum256([]byte(token)), a.cfg.PasswordHash.Fingerprint(), a.clock())

	return token, err
}

func newToken() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// lookup returns the live session of a token hash.
func (a *Auth) lookup(ctx context.Context, hash [32]byte) (sqlite.UISession, error) {
	s, err := a.store.UISession(ctx, hash)
	if errors.Is(err, sqlite.ErrNotFound) {
		return s, errNoSession
	}
	if err != nil {
		return s, err
	}
	now := a.clock()
	if s.Fingerprint != a.cfg.PasswordHash.Fingerprint() ||
		now.Sub(s.LastSeenAt) >= a.cfg.IdleTimeout || now.Sub(s.CreatedAt) >= a.cfg.MaxAge {
		return s, errNoSession
	}

	return s, nil
}

// end deletes a session and closes what watches it.
func (a *Auth) end(ctx context.Context, hash [32]byte) error {
	if err := a.store.DeleteUISession(ctx, hash); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.release(hash)

	return nil
}

// release closes the watch channel of a session. a.mu is held.
func (a *Auth) release(hash [32]byte) {
	if done, ok := a.watchers[hash]; ok {
		close(done)
		delete(a.watchers, hash)
	}
}

// Watch returns a channel that is closed when the token's session ends by
// logout or expiry, or cannot be checked any more. It is closed already for a
// token without a session.
func (a *Auth) Watch(token string) <-chan struct{} {
	return a.watch(sha256.Sum256([]byte(token)))
}

func (a *Auth) watch(hash [32]byte) <-chan struct{} {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	// Checking under the lock means a logout either is seen here or closes
	// the channel afterwards.
	if _, err := a.lookup(ctx, hash); err != nil || a.closed {
		done := make(chan struct{})
		close(done)

		return done
	}
	done, ok := a.watchers[hash]
	if !ok {
		done = make(chan struct{})
		a.watchers[hash] = done
		go a.follow(hash, done)
	}

	return done
}

// follow checks a watched session until it ends.
func (a *Auth) follow(hash [32]byte, done chan struct{}) {
	defer a.recoverFollow(hash, done)
	for {
		a.mu.Lock()
		after := a.after
		a.mu.Unlock()
		select {
		case <-done:
			return
		case <-after(watchInterval):
		}
		if a.recheck(hash) != nil {
			a.releaseWatcher(hash, done)

			return
		}
	}
}

// recheck looks the session up again; an open connection counts as use.
func (a *Auth) recheck(hash [32]byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	a.mu.Lock()
	open := a.open[hash] > 0
	a.mu.Unlock()
	if open {
		return a.use(ctx, hash)
	}
	_, err := a.lookup(ctx, hash)

	return err
}

// recoverFollow keeps a panic from ending the server. The session cannot be
// checked any more, so its connections are closed. The panic's value is left
// out of the log, as it may quote what a user sent.
func (a *Auth) recoverFollow(hash [32]byte, done chan struct{}) {
	if p := recover(); p != nil {
		slog.Error("watching a UI session panicked", "type", fmt.Sprintf("%T", p), "stack", string(debug.Stack()))
		a.releaseWatcher(hash, done)
	}
}

// releaseWatcher releases the watcher that done belongs to, if it still stands.
func (a *Auth) releaseWatcher(hash [32]byte, done chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watchers[hash] == done {
		a.release(hash)
	}
}

// Close closes all watch channels, which closes the live connections.
func (a *Auth) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	for hash := range a.watchers {
		a.release(hash)
	}
}
