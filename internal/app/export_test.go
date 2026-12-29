package app

import (
	"context"
	"time"
)

// Sweep runs the sweep that Start repeats.
func Sweep(ctx context.Context, a *App) error { return a.sessions.Sweep(ctx) }

// SetDrainTimeout replaces how long shutdown waits for running requests.
func SetDrainTimeout(a *App, d time.Duration) { a.drainTimeout = d }

// SetCleanupEvery replaces the cleanup interval, before Start.
func SetCleanupEvery(a *App, d time.Duration) { a.cleanupEvery = d }

// CloseStore breaks the database under a running server.
func CloseStore(a *App) error { return a.store.Close() }
