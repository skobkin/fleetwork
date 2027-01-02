package apitoken_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/auth/apitoken"
	"fleetwork/internal/persistence/sqlite"
)

const waitFor = 10 * time.Second

// flaky is a store that can be made to fail or to panic.
type flaky struct {
	*sqlite.Store
	mu            sync.Mutex
	read, write   error
	panics        bool
	reads, writes int
	afterRead     func() // runs after a token is read
	// hang makes a read wait until its context ends, and is told of each.
	hang chan struct{}
}

func (f *flaky) broken(read, write error, panics bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read, f.write, f.panics = read, write, panics
}

func (f *flaky) counts() (reads, writes int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reads, f.writes
}

func (f *flaky) APITokenByPrefix(ctx context.Context, prefix string) (sqlite.APITokenKey, error) {
	f.mu.Lock()
	f.reads++
	err, panics, hang, after := f.read, f.panics, f.hang, f.afterRead
	f.mu.Unlock()
	if hang != nil {
		hang <- struct{}{}
		<-ctx.Done()

		return sqlite.APITokenKey{}, ctx.Err()
	}
	if panics {
		panic("SECRET-VALUE")
	}
	if err != nil {
		return sqlite.APITokenKey{}, err
	}

	found, err := f.Store.APITokenByPrefix(ctx, prefix)
	if after != nil {
		after()
	}

	return found, err
}

func (f *flaky) TouchAPIToken(ctx context.Context, id int64, now time.Time) error {
	f.mu.Lock()
	f.writes++
	err := f.write
	f.mu.Unlock()
	if err != nil {
		return err
	}

	return f.Store.TouchAPIToken(ctx, id, now)
}

// logs collects what is logged, also from other goroutines.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.b.String()
}

func capture(t *testing.T) *logs {
	t.Helper()
	l := &logs{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return l
}

type fixture struct {
	t       *testing.T
	path    string
	store   *flaky
	now     time.Time
	auth    *apitoken.Auth
	handler http.Handler
	last    *http.Request // what reached the handler behind the token check
	// waiting gets a value when a watcher starts to wait; tick ends the wait.
	waiting chan time.Duration
	tick    chan time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "f.db")
	db, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{
		t: t, path: path, store: &flaky{Store: db}, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		waiting: make(chan time.Duration, 16), tick: make(chan time.Time),
	}
	f.auth = apitoken.New(f.store, func() time.Time { return f.now })
	t.Cleanup(f.auth.Close)
	apitoken.SetAfter(f.auth, func(d time.Duration) <-chan time.Time {
		f.waiting <- d

		return f.tick
	})
	cookie := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-Cookie-Path", "yes") })
	}
	f.handler = f.auth.Or(cookie)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { f.last = r }))

	return f
}

func (f *fixture) token(name string) (int64, string) {
	f.t.Helper()
	token, prefix, hash, err := apitoken.Generate()
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := f.store.CreateAPIToken(context.Background(), name, prefix, hash, f.now)
	if err != nil {
		f.t.Fatal(err)
	}

	return m.ID, token
}

func (f *fixture) do(ctx context.Context, authorization ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/me", nil)
	for _, a := range authorization {
		r.Header.Add("Authorization", a)
	}
	w := httptest.NewRecorder()
	f.last = nil
	f.handler.ServeHTTP(w, r)

	return w
}

// request returns a request that has passed the check, with its context.
func (f *fixture) request(ctx context.Context, token string) *http.Request {
	f.t.Helper()
	if w := f.do(ctx, "Bearer "+token); w.Code != 200 || f.last == nil {
		f.t.Fatalf("refused: %d %s", w.Code, w.Body)
	}

	return f.last
}

// waits waits until a watcher waits for the next tick.
func (f *fixture) waits() time.Duration {
	f.t.Helper()
	select {
	case d := <-f.waiting:
		return d
	case <-time.After(waitFor):
		f.t.Fatal("no watcher is waiting")

		return 0
	}
}

// recheck makes the only watcher look once and waits until it has.
func (f *fixture) recheck() {
	f.t.Helper()
	select {
	case f.tick <- f.now:
	case <-time.After(waitFor):
		f.t.Fatal("no watcher takes the tick")
	}
}

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func await(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(waitFor):
		t.Fatal("not closed")
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWhichCheck(t *testing.T) {
	f := newFixture(t)
	id, token := f.token("phone")
	for name, c := range map[string]struct {
		headers []string
		path    string // "token" or "cookie"
		status  int
	}{
		"none":             {nil, "cookie", 200},
		"token":            {[]string{"Bearer " + token}, "token", 200},
		"lower case":       {[]string{"bearer " + token}, "token", 200},
		"upper case":       {[]string{"BEARER " + token}, "token", 200},
		"malformed token":  {[]string{"Bearer fwa_nonsense"}, "token", 401},
		"more behind":      {[]string{"Bearer " + token + " x"}, "token", 401},
		"bare scheme":      {[]string{"Bearer fwa_"}, "token", 401},
		"machine key":      {[]string{"Bearer fw_abcdefgh_x"}, "cookie", 200},
		"a proxy's header": {[]string{"Basic dXNlcjpwYXNz"}, "cookie", 200},
		"another bearer":   {[]string{"Bearer eyJhbGciOi"}, "cookie", 200},
		"token, no scheme": {[]string{token}, "cookie", 200},
		"two headers":      {[]string{"Bearer " + token, "Bearer " + token}, "cookie", 200},
		"proxy and token":  {[]string{"Basic dXNlcjpwYXNz", "Bearer " + token}, "cookie", 200},
		"upper-case value": {[]string{"Bearer " + strings.ToUpper(token)}, "cookie", 200},
	} {
		w := f.do(t.Context(), c.headers...)
		path := "token"
		if w.Header().Get("X-Cookie-Path") != "" {
			path = "cookie"
		}
		if w.Code != c.status || path != c.path {
			t.Errorf("%s: %d by the %s", name, w.Code, path)
		}
		if path == "token" && c.status == 200 {
			if got, ok := httpapi.APITokenFrom(f.last.Context()); !ok || got != id {
				t.Errorf("%s: token %d attached, %v", name, got, ok)
			}
		}
	}
}

func TestRefusesAlike(t *testing.T) {
	f := newFixture(t)
	_, token := f.token("phone")
	revokedID, revoked := f.token("old")
	if err := f.auth.Revoke(t.Context(), revokedID); err != nil {
		t.Fatal(err)
	}
	if err := f.auth.Revoke(t.Context(), revokedID); !errors.Is(err, sqlite.ErrNotFound) {
		t.Errorf("revoked twice: %v", err)
	}
	other, _, _, err := apitoken.Generate()
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for name, bad := range map[string]string{
		"malformed": "fwa_nonsense",
		"unknown":   other,
		"forged":    token[:13] + other[13:], // the right prefix with the wrong secret
		"revoked":   revoked,
	} {
		w := f.do(t.Context(), "Bearer "+bad)
		if w.Code != 401 || w.Header().Get("WWW-Authenticate") != "Bearer" || f.last != nil {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
		if first == "" {
			first = w.Body.String()
		} else if w.Body.String() != first {
			t.Errorf("%s: answer differs: %s", name, w.Body)
		}
	}
}

func TestRate(t *testing.T) {
	f := newFixture(t)
	_, token := f.token("phone")
	_, second := f.token("tablet")
	forged := token[:13] + second[13:]
	for range httpapi.RateBurst {
		// Requests that don't authenticate must not use the allowance.
		f.do(t.Context(), "Bearer "+forged)
	}
	for i := range httpapi.RateBurst {
		if w := f.do(t.Context(), "Bearer "+token); w.Code != 200 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	w := f.do(t.Context(), "Bearer "+token)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || f.last != nil {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if w := f.do(t.Context(), "Bearer "+second); w.Code != 200 {
		t.Errorf("another token: %d", w.Code)
	}
	f.now = f.now.Add(time.Second)
	if w := f.do(t.Context(), "Bearer "+token); w.Code != 200 {
		t.Errorf("a second later: %d", w.Code)
	}
}

func TestLastUse(t *testing.T) {
	f := newFixture(t)
	log := capture(t)
	id, token := f.token("phone")
	used := func() *time.Time {
		list, err := f.store.APITokens(context.Background())
		if err != nil || list[0].ID != id {
			t.Fatal(list, err)
		}

		return list[0].LastUsedAt
	}
	f.request(t.Context(), token)
	first := f.now
	f.now = f.now.Add(59 * time.Second)
	f.request(t.Context(), token)
	if got := used(); got == nil || !got.Equal(first) {
		t.Errorf("%v", got)
	}
	f.now = first.Add(time.Minute)
	f.request(t.Context(), token)
	if got := used(); !got.Equal(f.now) {
		t.Errorf("%v", got)
	}
	// A failed write doesn't fail the request, and it is not tried again at once.
	f.store.broken(nil, errors.New("disk is full"), false)
	f.now = f.now.Add(time.Minute)
	_, before := f.store.counts()
	f.request(t.Context(), token)
	f.request(t.Context(), token)
	if _, after := f.store.counts(); after != before+1 {
		t.Errorf("%d writes", after-before)
	}
	if out := log.String(); strings.Count(out, "disk is full") != 1 || strings.Contains(out, token[13:]) {
		t.Errorf("log: %s", out)
	}
}

// An app may hang up at any moment; the use it made still counts.
func TestLastUseOfADroppedRequest(t *testing.T) {
	f := newFixture(t)
	log := capture(t)
	_, token := f.token("phone")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.store.afterRead = cancel
	f.request(ctx, token)
	list, err := f.store.APITokens(t.Context())
	if err != nil || list[0].LastUsedAt == nil || !list[0].LastUsedAt.Equal(f.now) {
		t.Errorf("%+v %v", list, err)
	}
	if out := log.String(); strings.Contains(out, "level=ERROR") {
		t.Errorf("log: %s", out)
	}
}

func TestStoreFailureKeepsSecrets(t *testing.T) {
	f := newFixture(t)
	log := capture(t)
	_, token := f.token("phone")
	f.store.broken(errors.New("disk on fire"), nil, false)
	w := f.do(t.Context(), "Bearer "+token)
	if w.Code != 500 || strings.Contains(w.Body.String(), "fire") || f.last != nil {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	out := log.String()
	if !strings.Contains(out, "disk on fire") || strings.Contains(out, token[4:12]) || strings.Contains(out, token[13:]) {
		t.Errorf("log: %s", out)
	}
}

func TestRevokeClosesAtOnce(t *testing.T) {
	f := newFixture(t)
	id, token := f.token("phone")
	_, second := f.token("tablet")
	first := f.auth.WatchRequest(f.request(t.Context(), token))
	also := f.auth.WatchRequest(f.request(t.Context(), token))
	kept := f.auth.WatchRequest(f.request(t.Context(), second))
	if closed(first) || closed(also) || closed(kept) {
		t.Fatal("closed at once")
	}
	if err := f.auth.Revoke(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if !closed(first) || !closed(also) || closed(kept) {
		t.Error("the wrong channels are closed")
	}
	eventually(t, "the watchers", func() bool { return apitoken.Watching(f.auth) == 1 })
}

func TestRevocationElsewhereClosesAtTheRecheck(t *testing.T) {
	f := newFixture(t)
	id, token := f.token("phone")
	done := f.auth.WatchRequest(f.request(t.Context(), token))
	if d := f.waits(); d != 30*time.Second {
		t.Errorf("every %v", d)
	}
	f.recheck()
	f.waits()
	if closed(done) {
		t.Fatal("closed without a reason")
	}
	// What the command line does, from its own connection.
	other, err := sqlite.Open(t.Context(), f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := other.DeleteAPIToken(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	f.recheck()
	await(t, done)
}

// A revocation before the socket is watched is seen when it connects.
func TestRevokedBeforeWatching(t *testing.T) {
	f := newFixture(t)
	id, token := f.token("phone")
	r := f.request(t.Context(), token)
	if err := f.auth.Revoke(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if !closed(f.auth.WatchRequest(r)) || apitoken.Watching(f.auth) != 0 {
		t.Error("the revoked token is watched")
	}
	if !closed(f.auth.WatchRequest(httptest.NewRequest("GET", "/api/v1/ws", nil))) {
		t.Error("a request without a token is watched")
	}
}

// Only a missing token closes the channel: a store that fails says nothing
// about the token.
func TestFailingStoreKeepsTheSocket(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		panics bool
		logged string
	}{
		"error": {errors.New("disk on fire"), false, "disk on fire"},
		"panic": {nil, true, "panicked"},
	} {
		for _, when := range []string{"at connect", "later"} {
			t.Run(name+" "+when, func(t *testing.T) {
				f := newFixture(t)
				log := capture(t)
				id, token := f.token("phone")
				r := f.request(t.Context(), token)
				if when == "at connect" {
					f.store.broken(c.err, nil, c.panics)
				}
				done := f.auth.WatchRequest(r)
				f.waits()
				f.store.broken(c.err, nil, c.panics)
				f.recheck()
				f.waits()
				out := log.String()
				if closed(done) || !strings.Contains(out, c.logged) {
					t.Fatalf("closed %v, log: %s", closed(done), out)
				}
				if strings.Contains(out, "SECRET-VALUE") || strings.Contains(out, token[13:]) {
					t.Errorf("log: %s", out)
				}
				// It is retried, so a revocation is still noticed.
				f.store.broken(nil, nil, false)
				if err := f.store.DeleteAPIToken(t.Context(), id); err != nil {
					t.Fatal(err)
				}
				f.recheck()
				await(t, done)
			})
		}
	}
}

func TestOpenSocketCountsAsUse(t *testing.T) {
	f := newFixture(t)
	_, token := f.token("phone")
	f.auth.WatchRequest(f.request(t.Context(), token))
	f.waits()
	f.now = f.now.Add(time.Hour)
	f.recheck()
	f.waits()
	list, err := f.store.APITokens(t.Context())
	if err != nil || list[0].LastUsedAt == nil || !list[0].LastUsedAt.Equal(f.now) {
		t.Errorf("%+v %v", list, err)
	}
}

func TestWatchingEndsWithTheRequest(t *testing.T) {
	f := newFixture(t)
	_, token := f.token("phone")
	ctx, cancel := context.WithCancel(t.Context())
	done := f.auth.WatchRequest(f.request(ctx, token))
	f.waits()
	cancel()
	eventually(t, "the watcher", func() bool { return apitoken.Watching(f.auth) == 0 })
	reads, _ := f.store.counts()
	select {
	case f.tick <- f.now:
		t.Error("the watcher still runs")
	case <-time.After(50 * time.Millisecond):
	}
	if after, _ := f.store.counts(); after != reads || closed(done) {
		t.Errorf("%d reads after the request, closed %v", after-reads, closed(done))
	}
}

// A shutdown says nothing about the tokens, so it closes no channel.
func TestCloseKeepsTheChannelsOpen(t *testing.T) {
	f := newFixture(t)
	_, token := f.token("phone")
	r := f.request(t.Context(), token)
	done := f.auth.WatchRequest(r)
	f.waits()
	f.auth.Close()
	f.auth.Close()
	if closed(done) || closed(f.auth.WatchRequest(r)) {
		t.Error("closed by the shutdown")
	}
	select {
	case f.tick <- f.now:
		t.Error("a watcher still runs")
	case <-time.After(50 * time.Millisecond):
	}
}

// A shutdown must not wait for a database that does not answer.
func TestCloseCutsShortACheck(t *testing.T) {
	for _, when := range []string{"at connect", "at a recheck"} {
		t.Run(when, func(t *testing.T) {
			f := newFixture(t)
			log := capture(t)
			_, token := f.token("phone")
			r := f.request(t.Context(), token)
			hang := make(chan struct{}, 1)
			block := func() {
				f.store.mu.Lock()
				defer f.store.mu.Unlock()
				f.store.hang = hang
			}
			connected := make(chan struct{})
			if when == "at connect" {
				block()
			}
			go func() {
				defer close(connected)
				f.auth.WatchRequest(r)
			}()
			if when == "at a recheck" {
				await(t, connected)
				f.waits()
				block()
				f.recheck()
			}
			select {
			case <-hang:
			case <-time.After(waitFor):
				t.Fatal("the store was not asked")
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				f.auth.Close()
			}()
			// Well below the store's own time limit.
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("Close waits for the store")
			}
			await(t, connected)
			if out := log.String(); strings.Contains(out, "level=ERROR") {
				t.Errorf("log: %s", out)
			}
		})
	}
}
