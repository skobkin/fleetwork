package app

import (
	"context"
	"net/http"
	"time"

	"fleetwork/internal/auth/apitoken"
)

// Tokens is the check of the apps' tokens.
func Tokens(a *App) *apitoken.Auth { return a.tokens }

// Sweep runs the sweep that Start repeats.
func Sweep(ctx context.Context, a *App) error { return a.sessions.Sweep(ctx) }

// Prune runs the pruning that Start repeats.
func Prune(ctx context.Context, a *App) error { return a.sessions.Prune(ctx) }

// SetDrainTimeout replaces how long shutdown waits for running requests.
func SetDrainTimeout(a *App, d time.Duration) { a.drainTimeout = d }

// SetCleanupEvery replaces the cleanup interval, before Start.
func SetCleanupEvery(a *App, d time.Duration) { a.cleanupEvery = d }

// Limits are the two time limits of a shutdown.
func Limits(a *App) (drain, closing time.Duration) { return a.drainTimeout, a.closeTimeout }

// HTTPServer is the server that Serve runs.
func HTTPServer(h http.Handler) *http.Server { return newHTTPServer(h) }

// SetProbe replaces what the health check asks the database.
func SetProbe(a *App, probe func(context.Context) error) { a.health.probe = probe }

// BeforeStoreClose runs check just before the database is closed.
func BeforeStoreClose(a *App, check func()) {
	closeStore := a.closeStore
	a.closeStore = func() error {
		check()

		return closeStore()
	}
}
