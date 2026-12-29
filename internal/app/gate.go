package app

import (
	"context"
	"net/http"
	"sync"

	httpapi "fleetwork/internal/api/http"
)

// gate counts the requests being served. They include the WebSockets, which
// http.Server.Shutdown neither waits for nor closes.
type gate struct {
	mu      sync.Mutex
	stopped bool
	running sync.WaitGroup
}

func (g *gate) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.enter() {
			httpapi.WriteProblem(w, http.StatusServiceUnavailable, "the server is shutting down")

			return
		}
		defer g.running.Done()
		next.ServeHTTP(w, r)
	})
}

func (g *gate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.stopped {
		g.running.Add(1)
	}

	return !g.stopped
}

// stop refuses all further requests.
func (g *gate) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
}

// wait returns when the requests have ended. Call it after stop.
func (g *gate) wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		g.running.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
