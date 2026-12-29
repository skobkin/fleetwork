package ui_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	if w.Code != http.StatusNoContent {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}

	return sessionCookie(t, w)
}

func cookieNamed(t *testing.T, w *httptest.ResponseRecorder, suffix string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if strings.TrimPrefix(c.Name, "__Host-") == suffix {
			return c
		}
	}
	t.Fatalf("no cookie %s: %d %s", suffix, w.Code, w.Body)

	return nil
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()

	return cookieNamed(t, w, "fleetwork")
}

func deviceCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()

	return cookieNamed(t, w, "fleetwork-device")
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
	c = sessionCookie(t, w)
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
	if w.Code != 204 || get(a, old) != 401 || get(a, sessionCookie(t, w)) != 200 {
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

// A stolen device cookie must not be able to lock its browser out: the same
// password works without the cookie.
func TestSpentDeviceIsTreatedAsUnknown(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	d := deviceCookie(t, login{password: password}.do(a))
	for range 5 {
		login{password: "nope", addr: "203.0.113.1"}.do(a, d)
	}
	w := login{password: password}.do(a, d)
	if w.Code != 204 || deviceCookie(t, w).Value != d.Value {
		t.Fatalf("spent device: %d", w.Code)
	}
	// The address's limit applies now.
	for range 5 {
		if w := (login{password: "nope"}).do(a, d); w.Code != 401 {
			t.Fatalf("%d", w.Code)
		}
	}
	c.Add(time.Minute)
	if w := (login{password: password}).do(a, d); w.Code != 429 || w.Header().Get("Retry-After") != "840" {
		t.Errorf("both spent: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
}

// fill uses up the overall limit of unknown devices, one address each.
func fill(t *testing.T, a *ui.Auth, n int) {
	t.Helper()
	for i := range n {
		if w := (login{password: "nope", addr: addr(i)}).do(a); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
}

func addr(i int) string { return fmt.Sprintf("198.18.%d.%d", i/250, i%250) }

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
	fill(t, a, 300-12)
	if w := (login{password: password, addr: "203.0.113.1"}).do(a); w.Code != 429 {
		t.Errorf("after 300 failures: %d", w.Code)
	}
}

func TestLimitOverall(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	fill(t, a, 300)
	w := login{password: password}.do(a)
	if w.Code != 429 || w.Header().Get("Retry-After") != "900" {
		t.Errorf("%d %q", w.Code, w.Header().Get("Retry-After"))
	}
	c.Add(15 * time.Minute)
	signIn(t, a)
}

func TestDeviceCookie(t *testing.T) {
	store := newStore(t)
	a := newAuth(t, store, config(t), newClock())
	w := login{password: password}.do(a)
	d := deviceCookie(t, w)
	if d.Name != "__Host-fleetwork-device" || !d.Secure || !d.HttpOnly || d.SameSite != http.SameSiteStrictMode ||
		d.Path != "/" || d.Domain != "" || d.MaxAge != 365*24*3600 {
		t.Errorf("cookie %+v", d)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(d.Value); err != nil || len(raw) != 32 {
		t.Errorf("token %q", d.Value)
	}
	if _, err := store.UIDevice(t.Context(), sha256.Sum256([]byte(d.Value))); err != nil {
		t.Errorf("by hash: %v", err)
	}
	var plain [32]byte
	copy(plain[:], d.Value)
	if _, err := store.UIDevice(t.Context(), plain); err == nil {
		t.Error("the token itself is stored")
	}
	// The next login keeps the device.
	if again := deviceCookie(t, login{password: password}.do(a, d)); again.Value != d.Value {
		t.Error("a second device for one browser")
	}
	// It is not a session and never replaces the password.
	if get(a, &http.Cookie{Name: "__Host-fleetwork", Value: d.Value}) != 401 || get(a, d) != 401 {
		t.Error("the device cookie signs in")
	}
	if w := (login{password: "nope"}).do(a, d); w.Code != 401 {
		t.Errorf("wrong password with a device: %d", w.Code)
	}
	// Signing out keeps it.
	session := signIn(t, a)
	out := call(a, "POST", "/api/v1/logout", publicURL, session, a.Logout().ServeHTTP)
	if len(out.Result().Cookies()) != 1 || out.Result().Cookies()[0].Name != session.Name {
		t.Errorf("logout cookies %v", out.Result().Cookies())
	}
	if _, err := store.UIDevice(t.Context(), sha256.Sum256([]byte(d.Value))); err != nil {
		t.Errorf("after logout: %v", err)
	}

	cfg := config(t)
	cfg.PublicURL = "http://localhost:8080"
	local := newAuth(t, newStore(t), cfg, newClock())
	d = deviceCookie(t, login{password: password, origin: cfg.PublicURL}.do(local))
	if d.Name != "fleetwork-device" || d.Secure || !d.HttpOnly {
		t.Errorf("loopback cookie %+v", d)
	}
}

func TestKnownDeviceHasItsOwnLimit(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	d := deviceCookie(t, login{password: password}.do(a))
	// Neither a blocked address nor the overall limit holds the device up.
	for range 5 {
		login{password: "nope"}.do(a)
	}
	fill(t, a, 295)
	if w := (login{password: password}).do(a); w.Code != 429 {
		t.Fatalf("without the cookie: %d", w.Code)
	}
	if w := (login{password: password}).do(a, d); w.Code != 204 {
		t.Fatalf("with the cookie: %d", w.Code)
	}
	for range 5 {
		if w := (login{password: "nope"}).do(a, d); w.Code != 401 {
			t.Fatalf("%d", w.Code)
		}
	}
	w := login{password: password, addr: "203.0.113.5"}.do(a, d)
	if w.Code != 429 || w.Header().Get("Retry-After") != "900" {
		t.Errorf("limited device: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	c.Add(15 * time.Minute)
	if w := (login{password: password}).do(a, d); w.Code != 204 {
		t.Errorf("after the window: %d", w.Code)
	}
}

func TestUnknownDeviceCookie(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	for range 5 {
		login{password: "nope"}.do(a)
	}
	for _, value := range []string{"abc", base64.RawURLEncoding.EncodeToString(make([]byte, 32))} {
		forged := &http.Cookie{Name: "__Host-fleetwork-device", Value: value}
		if w := (login{password: password}).do(a, forged); w.Code != 429 {
			t.Errorf("%q: %d", value, w.Code)
		}
	}
}

func TestDevicesEnd(t *testing.T) {
	store, c := newStore(t), newClock()
	cfg := config(t)
	a := newAuth(t, store, cfg, c)
	var devices []*http.Cookie
	for range 20 {
		devices = append(devices, deviceCookie(t, login{password: password}.do(a)))
		c.Add(time.Minute)
	}
	// Using the oldest makes the second oldest the one to go.
	login{password: password}.do(a, devices[0])
	c.Add(time.Minute)
	devices = append(devices, deviceCookie(t, login{password: password}.do(a)))
	for i, d := range devices {
		_, err := store.UIDevice(t.Context(), sha256.Sum256([]byte(d.Value)))
		if (err != nil) != (i == 1) {
			t.Errorf("device %d: %v", i, err)
		}
	}

	// A year without a login ends a device.
	c.Add(365 * 24 * time.Hour)
	for range 5 {
		login{password: "nope"}.do(a)
	}
	if w := (login{password: password}).do(a, devices[0]); w.Code != 429 {
		t.Errorf("stale device: %d", w.Code)
	}
	if _, err := a.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UIDevice(t.Context(), sha256.Sum256([]byte(devices[0].Value))); err == nil {
		t.Error("stale device kept")
	}

}

// An attack may be the reason for a new password: the owner's browser must
// still be known afterwards.
func TestDevicesSurviveAPasswordChange(t *testing.T) {
	store, c := newStore(t), newClock()
	cfg := config(t)
	first := login{password: password, addr: "203.0.113.9"}.do(newAuth(t, store, cfg, c))
	session, d := sessionCookie(t, first), deviceCookie(t, first)
	cfg.PasswordHash = cheapHash(t, "another")
	a := newAuth(t, store, cfg, c)
	if get(a, session) != 401 {
		t.Error("the session survived")
	}
	fill(t, a, 300)
	// The cookie is only a limit of its own, not a password.
	if w := (login{password: password}).do(a, d); w.Code != 401 {
		t.Errorf("old password with the device: %d", w.Code)
	}
	if w := (login{password: "another"}).do(a, d); w.Code != 204 || deviceCookie(t, w).Value != d.Value {
		t.Errorf("known device: %d", w.Code)
	}
}

// A restart is the way in for a new browser during an attack.
func TestRestartClearsTheLoginLimits(t *testing.T) {
	store, c := newStore(t), newClock()
	cfg := config(t)
	a := newAuth(t, store, cfg, c)
	for range 5 {
		login{password: "nope"}.do(a)
	}
	fill(t, a, 295)
	for _, l := range []login{{password: password}, {password: password, addr: "203.0.113.1"}} {
		if w := l.do(a); w.Code != 429 {
			t.Fatalf("not limited: %d", w.Code)
		}
	}
	a = newAuth(t, store, cfg, c)
	signIn(t, a)
}

// Parallel logins must not all pass the limit check before one is counted.
func TestParallelLogins(t *testing.T) {
	for name, tc := range map[string]struct {
		parallel, want int
		device         bool
		addr           func(int) string
	}{
		"one address": {100, 5, false, func(int) string { return "192.0.2.1" }},
		"overall":     {400, 300, false, addr},
		"one device":  {400, 305, true, addr},
		// Its own five, then the five of the address.
		"one device and address": {100, 10, true, func(int) string { return "192.0.2.1" }},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAuth(t, newStore(t), config(t), newClock())
			var cookies []*http.Cookie
			if tc.device {
				cookies = append(cookies, deviceCookie(t, login{password: password, addr: "203.0.113.1"}.do(a)))
			}
			var verified atomic.Int32
			ui.SetVerify(a, func(string) bool {
				verified.Add(1)

				return false
			})
			ui.SetAfter(a, func(time.Duration) <-chan time.Time { return nil })
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range tc.parallel {
				wg.Go(func() {
					<-start
					login{password: "nope", addr: tc.addr(i)}.do(a, cookies...)
				})
			}
			close(start)
			wg.Wait()
			if got := verified.Load(); got != int32(tc.want) {
				t.Errorf("%d verifications, want %d", got, tc.want)
			}
		})
	}
}

// waitFor spins until a state that another goroutine reaches.
func waitFor(t *testing.T, what func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !what() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		runtime.Gosched()
	}
}

func TestKnownDevicesGoFirst(t *testing.T) {
	t.Run("known", func(t *testing.T) { testSlotOrder(t, false, []string{"known", "first", "second"}) })
	// A spent device queues like any other.
	t.Run("spent", func(t *testing.T) { testSlotOrder(t, true, []string{"first", "second", "known"}) })
}

func testSlotOrder(t *testing.T, spent bool, want []string) {
	t.Helper()
	a := newAuth(t, newStore(t), config(t), newClock())
	d := deviceCookie(t, login{password: password}.do(a))
	if spent {
		for range 5 {
			login{password: "nope", addr: "203.0.113.1"}.do(a, d)
		}
	}
	order := make(chan string, 8)
	release := make(chan struct{})
	ui.SetVerify(a, func(pw string) bool {
		order <- pw
		<-release

		return false
	})
	ui.SetAfter(a, func(time.Duration) <-chan time.Time { return nil })
	var wg sync.WaitGroup
	wg.Go(func() { login{password: "holder", addr: addr(0)}.do(a) })
	if got := <-order; got != "holder" {
		t.Fatal(got)
	}
	// Two unknown devices queue up, then the known one.
	for i, pw := range []string{"first", "second", "known"} {
		wg.Go(func() {
			if pw == "known" {
				login{password: pw, addr: addr(i + 1)}.do(a, d)
			} else {
				login{password: pw, addr: addr(i + 1)}.do(a)
			}
		})
		waitFor(t, func() bool { return ui.Waiting(a) == i+1 })
	}
	close(release)
	wg.Wait()
	if got := []string{<-order, <-order, <-order}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

// A login given up while waiting for the hashing slot is not a failure.
func TestCancelledLoginDoesNotCount(t *testing.T) {
	a := newAuth(t, newStore(t), config(t), newClock())
	entered, release := make(chan struct{}, 8), make(chan struct{})
	ui.SetVerify(a, func(string) bool {
		entered <- struct{}{}
		<-release

		return false
	})
	ui.SetAfter(a, func(time.Duration) <-chan time.Time { return nil })
	var wg sync.WaitGroup
	wg.Go(func() { login{password: "x", addr: "192.0.2.3"}.do(a) })
	<-entered
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for range 10 {
		r := httptest.NewRequestWithContext(gone, "POST", "/api/v1/login", strings.NewReader(`{"password":"x"}`))
		r.Header.Set("Origin", publicURL)
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "192.0.2.1:1234"
		a.Login().ServeHTTP(httptest.NewRecorder(), r)
	}
	close(release)
	wg.Wait()
	for range 5 {
		if w := (login{password: "x"}).do(a); w.Code != 401 {
			t.Fatalf("%d", w.Code)
		}
	}
	if ui.Waiting(a) != 0 {
		t.Error("waiters left behind")
	}
}

func TestWarnsOnceAboutAnUntrustedProxy(t *testing.T) {
	logs := captureLogs(t)
	cfg := config(t)
	cfg.TrustedProxies = prefixes("10.0.0.0/8")
	a := newAuth(t, newStore(t), cfg, newClock())
	send := func(peer, forwarded string) {
		r := httptest.NewRequest("POST", "/api/v1/login", strings.NewReader(`{"password":"nope"}`))
		r.Header.Set("Origin", publicURL)
		r.Header.Set("Content-Type", "application/json")
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		r.RemoteAddr = peer + ":1"
		a.Login().ServeHTTP(httptest.NewRecorder(), r)
	}
	send("10.0.0.1", "203.0.113.7")
	send("192.0.2.1", "")
	if strings.Contains(logs.String(), "X-Forwarded-For") {
		t.Errorf("warned without reason: %s", logs)
	}
	send("192.0.2.1", "203.0.113.7")
	send("192.0.2.2", "203.0.113.8")
	if got := strings.Count(logs.String(), "X-Forwarded-For"); got != 1 {
		t.Errorf("%d warnings: %s", got, logs)
	}
}

type buffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.b.String()
}

func captureLogs(t *testing.T) *buffer {
	t.Helper()
	out := &buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return out
}

func TestNothingSecretIsLogged(t *testing.T) {
	logs := captureLogs(t)
	store := newStore(t)
	a := newAuth(t, store, config(t), newClock())
	login{password: "wrong-secret-password"}.do(a)
	w := login{password: password}.do(a)
	session, device := sessionCookie(t, w), deviceCookie(t, w)
	login{password: password}.do(a, session, device)
	login{body: `{"password":"body-secret"} trailing`}.do(a)
	_ = store.Close()
	login{password: password}.do(a, session, device)
	get(a, session)
	for _, secret := range []string{"wrong-secret-password", password, "body-secret", session.Value, device.Value} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logged %q: %s", secret, logs)
		}
	}
	if !strings.Contains(logs.String(), "failed login") {
		t.Error("nothing was captured")
	}
}

// An open socket counts as use, up to the absolute limit.
func TestOpenSocketKeepsTheSession(t *testing.T) {
	c := newClock()
	a := newAuth(t, newStore(t), config(t), c)
	ticks := make(chan time.Time)
	var every atomic.Int64
	ui.SetAfter(a, func(d time.Duration) <-chan time.Time {
		// The login asks for its five-second wait too.
		if d == 5*time.Second {
			return nil
		}
		every.Store(int64(d))

		return ticks
	})
	open := func(cookie *http.Cookie) (<-chan struct{}, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		var done <-chan struct{}
		call(a, "GET", "/api/v1/me", "", cookie, func(_ http.ResponseWriter, r *http.Request) {
			done = a.WatchRequest(r.WithContext(context.WithValue(ctx, ui.SessionKey{}, r.Context().Value(ui.SessionKey{}))))
		})

		return done, cancel
	}
	// check lets the watcher look once and waits until it has.
	check := func(done <-chan struct{}) {
		for range 2 {
			select {
			case ticks <- time.Time{}:
			case <-done:
			}
		}
	}

	cookie := signIn(t, a)
	done, cancel := open(cookie)
	defer cancel()
	for range 4 { // 24 days, far past the idle limit of 7
		c.Add(6 * 24 * time.Hour)
		check(done)
	}
	if closed(done) || get(a, cookie) != 200 {
		t.Fatal("an open socket did not keep the session")
	}
	c.Add(6 * 24 * time.Hour) // 30 days
	check(done)
	<-done
	if get(a, cookie) != 401 {
		t.Error("kept past the absolute limit")
	}
	if got := time.Duration(every.Load()); got != 30*time.Second {
		t.Errorf("checks every %v", got)
	}
	cancel()

	cookie = signIn(t, a)
	done, cancel = open(cookie)
	cancel()
	waitFor(t, func() bool { return ui.Open(a) == 0 })
	c.Add(6 * 24 * time.Hour)
	check(done)
	c.Add(24 * time.Hour)
	check(done)
	<-done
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
