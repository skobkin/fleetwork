package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	httpapi "fleetwork/internal/api/http"
)

// healthAge is how long an answer of the database is kept.
const healthAge = 5 * time.Second

var errNoProbe = errors.New("the health probe did not finish")

// health asks the database whether it can be used. The route is public, so the
// answer is kept for a while and callers that arrive during a probe share it.
type health struct {
	probe func(context.Context) error
	clock func() time.Time

	mu      sync.Mutex
	running chan struct{} // closed when the probe in progress ends
	at      time.Time     // of the last probe
	err     error         // its answer
	warned  bool          // that a caller gave up on the probe in progress
}

// check returns the latest answer, asking anew once it has aged.
func (h *health) check(ctx context.Context) error {
	done := h.refresh(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		h.gaveUp(done)

		return ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.err
}

// gaveUp leaves a trace of a caller that did not get the answer of the probe
// behind done: nothing else records its 503. Once a probe, as requests could
// flood the log.
func (h *health) gaveUp(done <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running == done && !h.warned {
		h.warned = true
		slog.Warn("a health check caller gave up before the probe ended")
	}
}

var fresh = func() chan struct{} {
	done := make(chan struct{})
	close(done)

	return done
}()

// refresh returns a channel that is closed once there is an answer to read.
func (h *health) refresh(ctx context.Context) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running != nil {
		return h.running
	}
	now := h.clock()
	// A negative age is a clock that has been set back.
	if age := now.Sub(h.at); !h.at.IsZero() && age >= 0 && age < healthAge {
		return fresh
	}
	h.running, h.warned = make(chan struct{}), false
	// The probe serves every caller, so it does not end with this one.
	go h.run(context.WithoutCancel(ctx), now, h.running)

	return h.running
}

func (h *health) run(ctx context.Context, at time.Time, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, httpapi.HealthTimeout)
	defer cancel()
	answer := errNoProbe // stays if the probe panics
	guard(ctx, "health probe", func(ctx context.Context) error {
		answer = h.probe(ctx)
		// Logged here, once a probe: requests could flood the log.
		if answer != nil {
			slog.Error("health check failed", "error", answer)
		}

		return nil
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.at, h.err, h.running = at, answer, nil
	close(done)
}
