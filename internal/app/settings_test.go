package app_test

import (
	"net/http"
	"testing"
	"time"

	"fleetwork/internal/app"
	"fleetwork/internal/buildinfo"
)

var settings = []string{
	"FW_RETENTION_DAYS=2", "FW_IDLE_END_HOURS=1",
	"FW_UI_SESSION_IDLE_DAYS=2", "FW_UI_SESSION_MAX_DAYS=3",
	"FW_TRUSTED_PROXIES=127.0.0.1",
}

func TestSessionSettingsAndClock(t *testing.T) {
	s := start(t, options{env: settings})
	s.login()
	var me struct {
		Version       string `json:"version"`
		PublicURL     string `json:"public_url"`
		RetentionDays int    `json:"retention_days"`
	}
	s.ui("GET", "/api/v1/me", "").into(t, http.StatusOK, &me)
	if me.PublicURL != s.url || me.RetentionDays != 2 || me.Version != buildinfo.Version {
		t.Errorf("me: %+v", me)
	}
	s.clock.Advance(time.Minute)
	m := s.createMachine("laptop")
	if !m.Machine.CreatedAt.Equal(s.clock.Now()) {
		t.Errorf("machine created at %v", m.Machine.CreatedAt)
	}
	s.hook(m.Key, "s1", "SessionStart")
	snapshot := await(t, s.dial(), "the snapshot", isSnapshot)
	if !snapshot.ServerTime.Equal(s.clock.Now()) {
		t.Errorf("the hub's time: %v", snapshot.ServerTime)
	}

	counts := func(step string, active, history int) {
		t.Helper()
		if a, h := len(s.sessions("active")), len(s.sessions("history")); a != active || h != history {
			t.Errorf("%s: %d active, %d in history", step, a, h)
		}
	}
	sweep := func(after time.Duration) {
		t.Helper()
		s.clock.Advance(after)
		if err := app.Sweep(t.Context(), s.app); err != nil {
			t.Fatal(err)
		}
		if err := app.Prune(t.Context(), s.app); err != nil {
			t.Fatal(err)
		}
	}
	sweep(59 * time.Minute)
	counts("before the idle end", 1, 0)
	sweep(2 * time.Minute)
	counts("after the idle end", 0, 1)
	sweep(47 * time.Hour)
	counts("within the retention", 0, 1)
	sweep(2 * time.Hour)
	counts("past the retention", 0, 0)
}

func TestLoginLifetimes(t *testing.T) {
	s := start(t, options{env: settings})
	me := func(after time.Duration, want int) {
		t.Helper()
		s.clock.Advance(after)
		if got := s.ui("GET", "/api/v1/me", ""); got.status != want {
			t.Errorf("after %v more: %d, want %d", after, got.status, want)
		}
	}
	s.login()
	me(49*time.Hour, http.StatusUnauthorized) // idle
	s.login()
	me(40*time.Hour, http.StatusOK)
	me(31*time.Hour, http.StatusOK)
	me(2*time.Hour, http.StatusUnauthorized) // too old, though used
}

func TestTrustedProxy(t *testing.T) {
	s := start(t, options{env: settings})
	login := func(client string) int {
		header := http.Header{
			"Origin": {s.url}, "Content-Type": {"application/json"}, "X-Forwarded-For": {client},
		}

		return s.send(s.client, "POST", "/api/v1/login", `{"password":"wrong"}`, header).status
	}
	for range 5 {
		login("203.0.113.1")
	}
	if a, b := login("203.0.113.1"), login("203.0.113.2"); a != http.StatusTooManyRequests || b != http.StatusUnauthorized {
		t.Errorf("the limit is not per client behind the proxy: %d %d", a, b)
	}
}

func TestRateLimit(t *testing.T) {
	s := start(t, options{})
	s.login()
	key := s.createMachine("laptop").Key
	body := s.event("s1", "SessionStart")
	allowed := func(want int) {
		t.Helper()
		for i := range want {
			if got := s.agent("POST", "/hooks/v1/event", body, key); got.status != http.StatusOK {
				t.Fatalf("request %d of %d: %d", i+1, want, got.status)
			}
		}
		if got := s.agent("POST", "/hooks/v1/event", body, key); got.status != http.StatusTooManyRequests {
			t.Errorf("after %d requests: %d", want, got.status)
		}
	}
	allowed(100)
	s.clock.Advance(time.Second)
	allowed(20)
}
