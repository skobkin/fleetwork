// Package app puts the server's parts together and runs them.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/api/ws"
	"fleetwork/internal/apidocs"
	"fleetwork/internal/auth/apitoken"
	"fleetwork/internal/auth/machinekey"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/config"
	"fleetwork/internal/fleet"
	"fleetwork/internal/frontend"
	"fleetwork/internal/ingest"
	"fleetwork/internal/mcpserver"
	"fleetwork/internal/persistence/sqlite"
)

const (
	// Together below the 10 s Docker gives a container to stop.
	drainTimeout = 7 * time.Second // for the running requests
	closeTimeout = 2 * time.Second // for the live connections and what was cut off

	cleanupEvery = time.Hour
)

// App is the assembled server. Use Serve, or Handler with Start; end with
// Close.
type App struct {
	store    *sqlite.Store
	auth     *ui.Auth
	tokens   *apitoken.Auth
	hub      *ws.Hub
	sessions *fleet.Service
	handler  http.Handler
	requests gate
	health   *health

	drainTimeout, closeTimeout, cleanupEvery time.Duration
	closeStore                               func() error

	background sync.WaitGroup
	cancel     context.CancelFunc // of the background work; set by Start
	close      sync.Once
	closeErr   error
}

// New opens the database and builds the server. clock is the only source of
// time.
func New(ctx context.Context, cfg config.Config, clock func() time.Time) (*App, error) {
	store, err := sqlite.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, databaseError(err)
	}
	a := &App{
		store: store, closeStore: store.Close, health: &health{probe: store.Ping, clock: clock},
		drainTimeout: drainTimeout, closeTimeout: closeTimeout, cleanupEvery: cleanupEvery,
	}
	if err := a.assemble(ctx, cfg, clock); err != nil {
		return nil, errors.Join(err, store.Close())
	}

	return a, nil
}

// databaseError names the variable to fix and leaves out its value, which a
// file system error would repeat.
func databaseError(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}

	return fmt.Errorf("FW_DB_PATH: cannot open the database: %w", err)
}

func (a *App) assemble(ctx context.Context, cfg config.Config, clock func() time.Time) error {
	auth, err := ui.New(ctx, a.store, ui.Config{
		PasswordHash: cfg.PasswordHash, PublicURL: cfg.PublicURL, TrustedProxies: cfg.TrustedProxies,
		IdleTimeout: cfg.UISessionIdle, MaxAge: cfg.UISessionMax,
	}, clock)
	if err != nil {
		return fmt.Errorf("set up the login (database at FW_DB_PATH): %w", err)
	}
	a.auth = auth
	tokens := apitoken.New(a.store, clock)
	a.tokens = tokens
	a.hub = ws.NewHub(a.store, cfg.PublicURL, func(r *http.Request) <-chan struct{} {
		if _, app := httpapi.APITokenFrom(r.Context()); app {
			return tokens.WatchRequest(r)
		}

		return auth.WatchRequest(r)
	}, clock)
	a.sessions = fleet.New(a.store, fleet.Config{
		IdleEnd:   cfg.IdleEnd,
		Retention: time.Duration(cfg.RetentionDays) * 24 * time.Hour,
	}, clock, a.hub)
	a.handler = a.requests.track(httpapi.NewRouter(httpapi.Deps{
		RequireUI:     auth.Require,
		RequireReader: tokens.Or(auth.Require),
		RequireMachine: machinekey.Require(machinekey.Config{
			Store: a.store, Clock: clock, Attach: httpapi.WithMachine, Refuse: httpapi.WriteProblem,
			PerSecond: httpapi.RatePerSecond, Burst: httpapi.RateBurst,
		}),
		Login:  auth.Login(),
		Logout: auth.Logout(),
		API: httpapi.NewAPI(httpapi.APIConfig{
			Store: a.store, Notify: a.hub, Sessions: a.sessions, Clock: clock, NewKey: machinekey.Generate,
			NewToken: apitoken.Generate, Tokens: tokens,
			Version: buildinfo.Version, PublicURL: cfg.PublicURL, RetentionDays: cfg.RetentionDays,
		}),
		WS:       a.hub,
		Hooks:    ingest.New(a.sessions, buildinfo.Version),
		MCP:      mcpserver.New(a.sessions),
		Docs:     apidocs.Handler(),
		Frontend: frontend.Handler(buildinfo.Version),
		Healthy:  a.health.check,
		HTTPS:    strings.HasPrefix(cfg.PublicURL, "https://"),
	}))

	return nil
}

// Handler serves all routes.
func (a *App) Handler() http.Handler { return a.handler }

// Start begins the background work, which goes on until Close. Call it once.
func (a *App) Start(ctx context.Context) {
	// The work must outlast ctx: requests are still served while it ends.
	ctx, a.cancel = context.WithCancel(context.WithoutCancel(ctx))
	a.background.Go(func() { guard(ctx, "sweep sessions", a.sessions.Run) })
	a.background.Go(func() { a.cleanUp(ctx) })
}

// cleanUp deletes expired logins now and then until ctx is cancelled.
func (a *App) cleanUp(ctx context.Context) {
	ticker := time.NewTicker(a.cleanupEvery)
	defer ticker.Stop()
	for {
		guard(ctx, "clean up logins", func(ctx context.Context) error {
			_, err := a.auth.Cleanup(ctx)

			return err
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// guard runs background work so that a panic does not take the server down. The
// panic's value is left out of the log, as it may quote what a user sent.
func guard(ctx context.Context, what string, task func(context.Context) error) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, what+" panicked", "type", fmt.Sprintf("%T", p), "stack", string(debug.Stack()))
		}
	}()
	if err := task(ctx); err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, what, "error", err)
	}
}

// newHTTPServer sets the timeouts that keep a slow client from holding a
// connection for ever.
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
}

// Serve runs the server on l until ctx is cancelled and then closes it.
func (a *App) Serve(ctx context.Context, l net.Listener) error {
	srv := newHTTPServer(a.handler)
	a.Start(ctx)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	select {
	case err := <-served:
		return errors.Join(fmt.Errorf("serve: %w", err), a.Close())
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.drainTimeout)
	defer cancel()
	var failed error
	if err := srv.Shutdown(drainCtx); err != nil {
		slog.Warn("cutting off the requests that are still running", "error", err)
		failed = srv.Close()
	}

	return errors.Join(failed, a.Close())
}

// Close ends everything in order: no new requests, then the live connections
// and the login, then the background work and last the database. It does not
// stop a listener: Serve does that first. It may be called again.
func (a *App) Close() error {
	a.close.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), a.closeTimeout)
		defer cancel()
		a.requests.stop()
		// Before the login: a socket that sees it end first tells the browser
		// that it has been signed out.
		a.hub.Close()
		if err := a.requests.wait(ctx); err != nil {
			slog.Warn("closing while requests are still running", "error", err)
		}
		a.auth.Close()
		a.tokens.Close()
		if a.cancel != nil {
			a.cancel()
		}
		a.background.Wait()
		a.closeErr = a.closeStore()
	})

	return a.closeErr
}
