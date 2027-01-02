package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fleetwork/internal/app"
	"fleetwork/internal/auth/apitoken"
	"fleetwork/internal/persistence/sqlite"
)

// stacks is what every goroutine is doing.
func stacks() string {
	b := make([]byte, 1<<21)

	return string(b[:runtime.Stack(b, true)])
}

func inStacks(frame string) int { return strings.Count(stacks(), frame) }

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for %s:\n%s", what, stacks())
		}
		time.Sleep(time.Millisecond) // polls; nothing here waits out a timeout
	}
}

// closingIn reports whether Close is waiting in the given function.
func closingIn(frame string) bool {
	for goroutine := range strings.SplitSeq(stacks(), "\n\n") {
		if strings.Contains(goroutine, "app.(*App).Close") && strings.Contains(goroutine, frame) {
			return true
		}
	}

	return false
}

func newApp(t *testing.T, clock func() time.Time) *app.App {
	t.Helper()
	a, err := app.New(t.Context(), loadConfig(t, "https://fw.example.com", dbPath(t), password), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	return a
}

// closeAndExpectWaiting closes a, which must wait in frame until release is
// called and only then close the database.
func closeAndExpectWaiting(t *testing.T, a *app.App, frame string, release, atStoreClose func()) {
	t.Helper()
	// Also when the test gives up, so that its cleanup can close a.
	release = sync.OnceFunc(release)
	t.Cleanup(release)
	var storeClosed atomic.Bool
	app.BeforeStoreClose(a, func() {
		atStoreClose()
		storeClosed.Store(true)
	})
	closed := make(chan error, 1)
	go func() { closed <- a.Close() }()
	waitUntil(t, "Close", func() bool { return storeClosed.Load() || closingIn(frame) })
	if storeClosed.Load() {
		t.Error("the database was closed too early")
	}
	release()
	select {
	case err := <-closed:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(waitFor):
		t.Fatal("Close did not return")
	}
	if !storeClosed.Load() {
		t.Error("the database was not closed")
	}
}

func TestDatabaseClosesAfterTheRequests(t *testing.T) {
	a := newApp(t, newClock().Now)
	body, send := io.Pipe()
	r := httptest.NewRequest("POST", "/api/v1/login", body)
	r.Header.Set("Origin", "https://fw.example.com")
	r.Header.Set("Content-Type", "application/json")
	go a.Handler().ServeHTTP(httptest.NewRecorder(), r)
	// It returns once the handler reads.
	if _, err := io.WriteString(send, "{"); err != nil {
		t.Fatal(err)
	}
	closeAndExpectWaiting(t, a, "app.(*gate).wait", func() { _ = send.Close() }, func() {})
}

func TestDatabaseClosesAfterTheBackgroundWork(t *testing.T) {
	clock := newClock()
	var hold atomic.Bool
	released := make(chan struct{})
	var entered sync.Once
	working := make(chan struct{})
	a := newApp(t, func() time.Time {
		if hold.Load() {
			entered.Do(func() { close(working) })
			<-released
		}

		return clock.Now()
	})
	hold.Store(true)
	a.Start(t.Context())
	<-working
	waitUntil(t, "both kinds of work", func() bool {
		return inStacks("app.(*App).cleanUp(") > 0 && inStacks("fleet.(*Service).Prune(") > 0
	})
	closeAndExpectWaiting(t, a, "sync.(*WaitGroup).Wait", func() { close(released) }, func() {
		if inStacks("app.(*App).cleanUp(")+inStacks("fleet.(*Service).Run(") > 0 {
			t.Error("the background work still runs")
		}
	})
}

func TestBackgroundWorkOutlastsTheContext(t *testing.T) {
	clock := newClock()
	var reads atomic.Int64
	a := newApp(t, func() time.Time {
		reads.Add(1)

		return clock.Now()
	})
	app.SetCleanupEvery(a, time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	a.Start(ctx)
	cancel()
	// Requests are still served now, so the work goes on.
	from := reads.Load()
	waitUntil(t, "more cleanups", func() bool { return reads.Load() > from+20 })
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if inStacks("app.(*App).cleanUp(") > 0 {
		t.Error("the work goes on after Close")
	}
}

// A request that outlasted the shutdown must not leave its watcher behind.
func TestCloseEndsTheTokenWatcher(t *testing.T) {
	db, clock := dbPath(t), newClock()
	a, err := app.New(t.Context(), loadConfig(t, "https://fw.example.com", db, password), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	other, err := sqlite.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	token, prefix, hash, err := apitoken.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.CreateAPIToken(t.Context(), "phone", prefix, hash, clock.Now()); err != nil {
		t.Fatal(err)
	}
	// A connection whose request never ends.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watched := false
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/ws", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	app.Tokens(a).Or(func(next http.Handler) http.Handler { return next })(
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			app.Tokens(a).WatchRequest(r)
			watched = true
		})).ServeHTTP(httptest.NewRecorder(), r)
	const watching = "apitoken.(*Auth).follow("
	if !watched {
		t.Fatal("the token was refused")
	}
	waitUntil(t, "the watcher", func() bool { return inStacks(watching) > 0 })
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if inStacks(watching) > 0 {
		t.Error("the watcher goes on after Close")
	}
}

func TestShutdownLimits(t *testing.T) {
	drain, closing := app.Limits(newApp(t, newClock().Now))
	// Docker kills a container 10 s after asking it to stop.
	if drain <= 0 || closing <= 0 || drain+closing >= 10*time.Second {
		t.Errorf("drain %v, close %v", drain, closing)
	}
	srv := app.HTTPServer(http.NotFoundHandler())
	for name, got := range map[string]time.Duration{
		"read header": srv.ReadHeaderTimeout, "read": srv.ReadTimeout,
		"write": srv.WriteTimeout, "idle": srv.IdleTimeout,
	} {
		if got <= 0 || got > 5*time.Minute {
			t.Errorf("%s timeout: %v", name, got)
		}
	}
}
