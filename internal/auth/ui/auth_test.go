package ui_test

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"

	"fleetwork/internal/auth/ui"
	"fleetwork/internal/persistence/sqlite"
)

const (
	password  = "correct horse"
	publicURL = "https://fw.example.com"
)

// cheapHash is a valid hash with the smallest parameters, so that tests that
// don't test hashing stay fast under -race.
func cheapHash(t *testing.T, pw string) ui.Hash {
	t.Helper()
	salt := []byte("0123456789abcdef")
	b64 := base64.RawStdEncoding
	h, err := ui.ParseHash(fmt.Sprintf("$argon2id$v=19$m=8,t=1,p=1$%s$%s",
		b64.EncodeToString(salt), b64.EncodeToString(argon2.IDKey([]byte(pw), salt, 1, 8, 1, 32))))
	if err != nil {
		t.Fatal(err)
	}

	return h
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newClock() *clock { return &clock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)} }

func newStore(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "fw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	return s
}

func config(t *testing.T) ui.Config {
	return ui.Config{
		PasswordHash: cheapHash(t, password), PublicURL: publicURL,
		IdleTimeout: 7 * 24 * time.Hour, MaxAge: 30 * 24 * time.Hour,
	}
}

func newAuth(t *testing.T, store ui.Store, cfg ui.Config, c *clock) *ui.Auth {
	t.Helper()
	a, err := ui.New(t.Context(), store, cfg, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)

	return a
}

type login struct {
	password, origin, addr, contentType, body string
}

func (l login) do(a *ui.Auth, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	if l.body == "" {
		l.body = `{"password":` + strconv.Quote(l.password) + `}`
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader(l.body))
	if l.origin != "-" {
		r.Header.Set("Origin", cmpOr(l.origin, publicURL))
	}
	r.Header.Set("Content-Type", cmpOr(l.contentType, "application/json"))
	r.RemoteAddr = cmpOr(l.addr, "192.0.2.1") + ":1234"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	a.Login().ServeHTTP(w, r)

	return w
}

func cmpOr(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

func signIn(t *testing.T, a *ui.Auth) *http.Cookie {
	t.Helper()
	w := login{password: password}.do(a)
	if w.Code != http.StatusNoContent || len(w.Result().Cookies()) != 1 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}

	return w.Result().Cookies()[0]
}

// call sends a request through Require and returns the status.
func call(a *ui.Auth, method, path, origin string, c *http.Cookie, h http.HandlerFunc) *httptest.ResponseRecorder {
	if h == nil {
		h = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "in") }
	}
	r := httptest.NewRequest(method, path, nil)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	a.Require(h).ServeHTTP(w, r)

	return w
}

func get(a *ui.Auth, c *http.Cookie) int { return call(a, "GET", "/api/v1/me", "", c, nil).Code }

func TestCookie(t *testing.T) {
	store := newStore(t)
	a := newAuth(t, store, config(t), newClock())
	c := signIn(t, a)
	if c.Name != "__Host-fleetwork" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode ||
		c.Path != "/" || c.Domain != "" || c.MaxAge != 30*24*3600 {
		t.Errorf("cookie %+v", c)
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil || len(raw) != 32 {
		t.Errorf("token %q", c.Value)
	}
	// Only the hash is stored.
	if _, err := store.UISession(t.Context(), sha256.Sum256([]byte(c.Value))); err != nil {
		t.Errorf("by hash: %v", err)
	}
	var plain [32]byte
	copy(plain[:], c.Value)
	if _, err := store.UISession(t.Context(), plain); err == nil {
		t.Error("the token itself is stored")
	}
	if signIn(t, a).Value == c.Value {
		t.Error("tokens repeat")
	}

	cfg := config(t)
	cfg.PublicURL = "http://127.0.0.1:8080"
	local := newAuth(t, newStore(t), cfg, newClock())
	w := login{password: password, origin: cfg.PublicURL}.do(local)
	c = w.Result().Cookies()[0]
	if c.Name != "fleetwork" || c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
		t.Errorf("loopback cookie %+v", c)
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	for name, change := range map[string]func(*ui.Config){
		"url":  func(c *ui.Config) { c.PublicURL = "" },
		"idle": func(c *ui.Config) { c.IdleTimeout = 0 },
		"max":  func(c *ui.Config) { c.MaxAge = 0 },
		"hash": func(c *ui.Config) { c.PasswordHash = ui.Hash{} },
	} {
		cfg := config(t)
		change(&cfg)
		if _, err := ui.New(t.Context(), newStore(t), cfg, time.Now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBadCredentials(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	for name, c := range map[string]struct {
		l      login
		status int
	}{
		"wrong":        {login{password: "nope"}, 401},
		"empty":        {login{body: `{"password":""}`}, 400},
		"not json":     {login{body: `password`}, 400},
		"unknown":      {login{body: `{"password":"x","user":"y"}`}, 400},
		"trailing":     {login{body: `{"password":"x"}{}`}, 400},
		"huge":         {login{body: `{"password":"` + strings.Repeat("a", 5000) + `"}`}, 400},
		"content type": {login{password: password, contentType: "text/plain"}, 400},
		"no origin":    {login{password: password, origin: "-"}, 403},
		"foreign":      {login{password: password, origin: "https://evil.example"}, 403},
		"prefix":       {login{password: password, origin: publicURL + ".evil.example"}, 403},
		"null":         {login{password: password, origin: "null"}, 403},
	} {
		c.l.addr = "192.0.2.9"
		if name != "wrong" {
			c.l.addr = "192.0.2.10"
		}
		w := c.l.do(a)
		if w.Code != c.status || len(w.Result().Cookies()) != 0 ||
			w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestLoginReplacesTheOldSession(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	old := signIn(t, a)
	w := login{password: password}.do(a, old)
	if w.Code != 204 || get(a, old) != 401 || get(a, w.Result().Cookies()[0]) != 200 {
		t.Errorf("%d", w.Code)
	}
}

func TestLimitPerAddress(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	var verified int
	ui.SetVerify(a, func(pw string) bool {
		verified++

		return pw == password
	})
	wrong := login{password: "nope"}
	for range 5 {
		if w := wrong.do(a); w.Code != 401 {
			t.Fatalf("%d", w.Code)
		}
		c.Add(time.Minute)
	}
	// The limit is checked before hashing, so even the right password waits.
	w := login{password: password}.do(a)
	if w.Code != 429 || w.Header().Get("Retry-After") != "600" || verified != 5 {
		t.Errorf("%d %q, %d hashes", w.Code, w.Header().Get("Retry-After"), verified)
	}
	if w := (login{password: password, addr: "192.0.2.2"}).do(a); w.Code != 204 {
		t.Errorf("another address: %d", w.Code)
	}
	c.Add(10*time.Minute - time.Second)
	if w := wrong.do(a); w.Code != 429 || w.Header().Get("Retry-After") != "1" {
		t.Errorf("just before: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	c.Add(time.Second)
	if w := wrong.do(a); w.Code != 401 {
		t.Errorf("after the window: %d", w.Code)
	}
}

func TestCorrectLoginResetsTheAddress(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	wrong := login{password: "nope"}
	for range 3 {
		for range 4 {
			if w := wrong.do(a); w.Code != 401 {
				t.Fatalf("%d", w.Code)
			}
		}
		signIn(t, a)
	}
	// The failures still count overall; the successes don't.
	for i := range 18 {
		addr := "198.51.100." + strconv.Itoa(i)
		if w := (login{password: "nope", addr: addr}).do(a); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := (login{password: password, addr: "203.0.113.1"}).do(a); w.Code != 429 {
		t.Errorf("31st attempt: %d", w.Code)
	}
}

func TestLimitOverall(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	for i := range 30 {
		if w := (login{password: "nope", addr: "198.51.100." + strconv.Itoa(i)}).do(a); w.Code != 401 {
			t.Fatalf("%d: %d", i, w.Code)
		}
	}
	w := login{password: password}.do(a)
	if w.Code != 429 || w.Header().Get("Retry-After") != "900" {
		t.Errorf("%d %q", w.Code, w.Header().Get("Retry-After"))
	}
	c.Add(15 * time.Minute)
	signIn(t, a)
}

func TestLimitBehindProxy(t *testing.T) {
	cfg := config(t)
	cfg.TrustedProxies = prefixes("10.0.0.0/8")
	a := newAuth(t, newStore(t), cfg, newClock())
	send := func(peer, forwarded, pw string) int {
		r := httptest.NewRequest("POST", "/api/v1/login", strings.NewReader(`{"password":"`+pw+`"}`))
		r.Header.Set("Origin", publicURL)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Forwarded-For", forwarded)
		r.RemoteAddr = peer + ":1"
		w := httptest.NewRecorder()
		a.Login().ServeHTTP(w, r)

		return w.Code
	}
	for range 5 {
		send("10.0.0.1", "203.0.113.7", "nope")
	}
	if got := send("10.0.0.1", "203.0.113.7", password); got != 429 {
		t.Errorf("same client: %d", got)
	}
	if got := send("10.0.0.1", "203.0.113.8", password); got != 204 {
		t.Errorf("another client: %d", got)
	}
	// Forwarding headers of an untrusted peer don't give it a new address.
	for i := range 5 {
		send("192.0.2.50", "203.0.113."+strconv.Itoa(100+i), "nope")
	}
	if got := send("192.0.2.50", "203.0.113.200", password); got != 429 {
		t.Errorf("spoofed header: %d", got)
	}
	// One IPv6 subscriber owns a whole /64.
	for i := range 5 {
		send("10.0.0.1", "2001:db8::"+strconv.Itoa(i+1), "nope")
	}
	if got := send("10.0.0.1", "2001:db8::ffff", password); got != 429 {
		t.Errorf("same /64: %d", got)
	}
}

func TestOneHashAtATime(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	entered, release := make(chan struct{}, 2), make(chan struct{})
	ui.SetVerify(a, func(pw string) bool {
		entered <- struct{}{}
		<-release

		return pw == password
	})
	waits := make(chan time.Duration, 1)
	expired := make(chan time.Time)
	ui.SetAfter(a, func(d time.Duration) <-chan time.Time {
		waits <- d

		return expired
	})

	first := make(chan int)
	go func() { first <- login{password: password}.do(a).Code }()
	<-entered
	<-waits
	second := make(chan *httptest.ResponseRecorder)
	go func() { second <- login{password: password, addr: "192.0.2.2"}.do(a) }()
	if d := <-waits; d != 5*time.Second {
		t.Errorf("waits %v", d)
	}
	expired <- time.Time{}
	w := <-second
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || len(entered) != 0 {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	close(release)
	if got := <-first; got != 204 {
		t.Errorf("first: %d", got)
	}
}

// A busy server is not a failed login.
func TestBusyDoesNotCount(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	entered, release := make(chan struct{}, 1), make(chan struct{})
	ui.SetVerify(a, func(string) bool {
		entered <- struct{}{}
		<-release

		return false
	})
	go login{password: "x", addr: "192.0.2.3"}.do(a)
	<-entered
	ui.SetAfter(a, func(time.Duration) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- time.Time{}

		return c
	})
	for range 10 {
		if w := (login{password: "x"}).do(a); w.Code != 503 {
			t.Fatalf("%d", w.Code)
		}
	}
	close(release)
}

func TestExpiry(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	idle := signIn(t, a)
	c.Add(7*24*time.Hour - time.Second)
	if get(a, idle) != 200 {
		t.Fatal("expired early")
	}
	// Use moves the idle limit.
	c.Add(7*24*time.Hour - time.Second)
	if get(a, idle) != 200 {
		t.Fatal("not extended")
	}
	c.Add(7 * 24 * time.Hour)
	if get(a, idle) != 401 {
		t.Error("idle session alive")
	}

	used := signIn(t, a)
	for range 29 {
		c.Add(24 * time.Hour)
		if get(a, used) != 200 {
			t.Fatal("expired early")
		}
	}
	c.Add(24 * time.Hour)
	if get(a, used) != 401 {
		t.Error("session older than 30 days alive")
	}
}

func TestRequire(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	c := signIn(t, a)
	forged := *c
	forged.Value = base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	short := *c
	short.Value = "abc"
	for name, cookie := range map[string]*http.Cookie{
		"none": nil, "forged": &forged, "short": &short,
		"wrong name": {Name: "fleetwork", Value: c.Value},
	} {
		w := call(a, "GET", "/api/v1/me", "", cookie, nil)
		if w.Code != 401 || w.Body.Len() == 0 || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for _, method := range []string{"POST", "DELETE", "PUT", "PATCH"} {
		for _, origin := range []string{"", "https://evil.example", "null", publicURL + "/"} {
			if got := call(a, method, "/api/v1/machines", origin, c, nil).Code; got != 403 {
				t.Errorf("%s %q: %d", method, origin, got)
			}
		}
		if got := call(a, method, "/api/v1/machines", publicURL, c, nil).Code; got != 200 {
			t.Errorf("%s: %d", method, got)
		}
	}
	for _, origin := range []string{"", "https://evil.example"} {
		if got := call(a, "GET", "/api/v1/ws", origin, c, nil).Code; got != 403 {
			t.Errorf("ws %q: %d", origin, got)
		}
	}
	if got := call(a, "GET", "/api/v1/ws", publicURL, c, nil).Code; got != 200 {
		t.Errorf("ws: %d", got)
	}
}

func TestLogout(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	c, other := signIn(t, a), signIn(t, a)
	done := a.Watch(c.Value)
	if closed(done) {
		t.Fatal("closed at once")
	}
	w := call(a, "POST", "/api/v1/logout", publicURL, c, a.Logout().ServeHTTP)
	if w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cleared := w.Result().Cookies()
	if len(cleared) != 1 || cleared[0].Name != c.Name || cleared[0].MaxAge >= 0 || !cleared[0].Secure || cleared[0].Path != "/" {
		t.Errorf("%+v", cleared)
	}
	<-done
	if get(a, c) != 401 || get(a, other) != 200 {
		t.Error("wrong session removed")
	}
	// Without Require there is nothing to sign out.
	bare := httptest.NewRecorder()
	a.Logout().ServeHTTP(bare, httptest.NewRequest("POST", "/api/v1/logout", nil))
	if bare.Code != 401 {
		t.Errorf("%d", bare.Code)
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

func TestWatch(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	ticks := make(chan time.Time)
	ui.SetAfter(a, func(time.Duration) <-chan time.Time { return ticks })
	if !closed(a.Watch("unknown")) || !closed(a.Watch("")) {
		t.Error("watching nothing")
	}
	// A request that did not pass Require is not watched either.
	if !closed(a.WatchRequest(httptest.NewRequest("GET", "/api/v1/ws", nil))) {
		t.Error("watching an anonymous request")
	}
	cookie := signIn(t, a)
	var done <-chan struct{}
	call(a, "GET", "/api/v1/me", "", cookie, func(_ http.ResponseWriter, r *http.Request) { done = a.WatchRequest(r) })
	ticks <- time.Time{}
	ticks <- time.Time{} // the first check has finished
	if closed(done) {
		t.Fatal("closed while valid")
	}
	c.Add(7 * 24 * time.Hour)
	// The second check may see the new time already and close without a tick.
	select {
	case ticks <- time.Time{}:
	case <-done:
	}
	<-done
	if !closed(a.Watch(cookie.Value)) {
		t.Error("expired session watched")
	}
}

func TestClose(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	c := signIn(t, a)
	done := a.Watch(c.Value)
	a.Close()
	<-done
	if !closed(a.Watch(c.Value)) {
		t.Error("watched after Close")
	}
}

func TestPasswordChangeEndsSessions(t *testing.T) {
	store, c := newStore(t), newClock()
	cfg := config(t)
	cookie := signIn(t, newAuth(t, store, cfg, c))
	if get(newAuth(t, store, cfg, c), cookie) != 200 {
		t.Fatal("a restart ended the session")
	}
	cfg.PasswordHash = cheapHash(t, "another")
	a := newAuth(t, store, cfg, c)
	if _, err := store.UISession(t.Context(), sha256.Sum256([]byte(cookie.Value))); err == nil {
		t.Error("not removed at startup")
	}
	if get(a, cookie) != 401 {
		t.Error("still signed in")
	}
}

func TestCleanup(t *testing.T) {
	store, c := newStore(t), newClock()
	a := newAuth(t, store, config(t), c)
	old := signIn(t, a)
	c.Add(6 * 24 * time.Hour)
	fresh := signIn(t, a)
	c.Add(24 * time.Hour)
	n, err := a.Cleanup(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := store.UISession(t.Context(), sha256.Sum256([]byte(old.Value))); err == nil {
		t.Error("expired session kept")
	}
	if get(a, fresh) != 200 {
		t.Error("fresh session removed")
	}
	// The total age counts too.
	for range 29 {
		c.Add(24 * time.Hour)
		get(a, fresh)
	}
	c.Add(24 * time.Hour)
	if n, err := a.Cleanup(t.Context()); err != nil || n != 1 {
		t.Errorf("%d %v", n, err)
	}
}

func TestStoreFailureFailsClosed(t *testing.T) {
	store := newStore(t)
	a := newAuth(t, store, config(t), newClock())
	c := signIn(t, a)
	_ = store.Close()
	if got := get(a, c); got != 500 {
		t.Errorf("request: %d", got)
	}
	if !closed(a.Watch(c.Value)) {
		t.Error("watched without a store")
	}
	if w := (login{password: password}).do(a); w.Code != 500 || len(w.Result().Cookies()) != 0 {
		t.Errorf("login: %d", w.Code)
	}
}

func prefixes(s string) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix(s)} }
