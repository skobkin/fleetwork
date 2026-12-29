package app_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fleetwork/internal/app"
)

func TestHealth(t *testing.T) {
	s := start(t, options{})
	health := func() response { return s.send(s.client, "GET", "/healthz", "", nil) }
	if got := health(); got.status != http.StatusOK || string(got.body) != "ok" {
		t.Fatalf("healthy: %d %q", got.status, got.body)
	}
	if err := os.Remove(s.db); err != nil {
		t.Fatal(err)
	}
	// The answer is kept for a while, as the route is public.
	s.clock.Advance(4 * time.Second)
	if got := health(); got.status != http.StatusOK {
		t.Errorf("within 5 s: %d", got.status)
	}
	s.clock.Advance(2 * time.Second)
	got := health()
	if got.status != http.StatusServiceUnavailable {
		t.Fatalf("broken database: %d %q", got.status, got.body)
	}
	for _, private := range []string{"sql", s.db, "no such"} {
		if strings.Contains(string(got.body), private) {
			t.Errorf("the answer tells %q: %s", private, got.body)
		}
	}
}

func TestHealthCheckIsSharedAndKept(t *testing.T) {
	var probes atomic.Int32
	release := make(chan struct{})
	clock := newClock()
	a, err := app.New(t.Context(), loadConfig(t, "https://fw.example.com", dbPath(t), password), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	app.SetProbe(a, func(ctx context.Context) error {
		probes.Add(1)
		<-release

		return ctx.Err()
	})
	ask := func(ctx context.Context) int {
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/healthz", nil))

		return w.Code
	}
	// A caller that gives up neither spoils the probe nor starts another.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if got := ask(gone); got != http.StatusServiceUnavailable {
		t.Errorf("a caller that has gone: %d", got)
	}
	const callers = 50
	var all sync.WaitGroup
	for range callers {
		all.Go(func() {
			if got := ask(t.Context()); got != http.StatusOK {
				t.Errorf("status %d", got)
			}
		})
	}
	waitUntil(t, "the callers", func() bool { return inStacks("app.(*health).check(") >= callers })
	close(release)
	all.Wait()
	clock.Advance(4 * time.Second)
	ask(t.Context())
	if got := probes.Load(); got != 1 {
		t.Errorf("%d probes", got)
	}
	clock.Advance(time.Second)
	ask(t.Context())
	// A clock set back must not keep an old answer.
	clock.Advance(-time.Hour)
	ask(t.Context())
	if got := probes.Load(); got != 3 {
		t.Errorf("%d probes after the answer aged", got)
	}
}

// A caller that gives up gets 503 with no failure to show for it, so the log
// says why, once for each probe.
func TestSlowHealthProbeIsLoggedOnce(t *testing.T) {
	messages := make(chan string, 1000)
	old := slog.Default()
	slog.SetDefault(slog.New(logged{Handler: slog.DiscardHandler, messages: messages}))
	t.Cleanup(func() { slog.SetDefault(old) })
	clock := newClock()
	a, err := app.New(t.Context(), loadConfig(t, "https://fw.example.com", dbPath(t), password), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	release := make(chan struct{})
	app.SetProbe(a, func(context.Context) error {
		<-release

		return nil
	})
	ask := func(ctx context.Context) {
		a.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/healthz", nil))
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for range 2 {
		for range 3 {
			ask(gone)
		}
		release <- struct{}{}
		ask(t.Context()) // the probe has ended
		clock.Advance(5 * time.Second)
	}
	warnings := 0
	for len(messages) > 0 {
		if <-messages == "a health check caller gave up before the probe ended" {
			warnings++
		}
	}
	if warnings != 2 {
		t.Errorf("%d warnings for two slow probes", warnings)
	}
}
