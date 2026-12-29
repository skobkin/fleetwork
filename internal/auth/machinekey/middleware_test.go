package machinekey

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/persistence/sqlite"
)

type machineIDKey struct{}

type fixture struct {
	store   *sqlite.Store
	now     time.Time
	handler http.Handler
	seen    []int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &fixture{store: store, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	f.handler = f.wrap(store)

	return f
}

func (f *fixture) wrap(lookup Lookup) http.Handler {
	require := Require(Config{
		Store: lookup,
		Clock: func() time.Time { return f.now },
		Attach: func(ctx context.Context, id int64) context.Context {
			return context.WithValue(ctx, machineIDKey{}, id)
		},
		Refuse: func(w http.ResponseWriter, status int, detail string) { http.Error(w, detail, status) },

		PerSecond: 20, Burst: 100,
	})

	return require(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		id, _ := r.Context().Value(machineIDKey{}).(int64)
		f.seen = append(f.seen, id)
	}))
}

func (f *fixture) machine(t *testing.T, name string) (int64, string) {
	t.Helper()
	key, prefix, hash, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.store.CreateMachine(context.Background(), name, prefix, hash, f.now)
	if err != nil {
		t.Fatal(err)
	}

	return m.ID, key
}

func (f *fixture) do(authorization ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	for _, a := range authorization {
		r.Header.Add("Authorization", a)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)

	return w
}

func TestRequireAcceptsBearer(t *testing.T) {
	f := newFixture(t)
	id, key := f.machine(t, "one")
	for _, header := range []string{"Bearer " + key, "bearer " + key} {
		if w := f.do(header); w.Code != http.StatusOK {
			t.Fatalf("status %d", w.Code)
		}
	}
	if len(f.seen) != 2 || f.seen[0] != id {
		t.Fatalf("machine not attached: %v", f.seen)
	}
}

func TestRequireRefusesAlike(t *testing.T) {
	f := newFixture(t)
	_, key := f.machine(t, "one")
	revokedID, revoked := f.machine(t, "two")
	if _, err := f.store.RevokeKey(context.Background(), revokedID, f.now); err != nil {
		t.Fatal(err)
	}
	other, _, _, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	// The right prefix with the wrong secret.
	forged := key[:12] + other[12:]

	var first string
	for name, headers := range map[string][]string{
		"missing":   nil,
		"empty":     {""},
		"token":     {"token " + key},
		"bare":      {key},
		"basic":     {"Basic " + key},
		"malformed": {"Bearer nonsense"},
		"unknown":   {"Bearer " + other},
		"forged":    {"Bearer " + forged},
		"revoked":   {"Bearer " + revoked},
		"twice":     {"Bearer " + key, "Bearer " + key},
	} {
		w := f.do(headers...)
		got := w.Body.String() + w.Header().Get("WWW-Authenticate")
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: status %d, challenge %q", name, w.Code, w.Header().Get("WWW-Authenticate"))
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Errorf("%s: answer differs: %q", name, got)
		}
	}
	if len(f.seen) != 0 {
		t.Errorf("handler reached: %v", f.seen)
	}
}

func TestRequireSeesRevocationAtOnce(t *testing.T) {
	f := newFixture(t)
	id, key := f.machine(t, "one")
	if w := f.do("Bearer " + key); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if _, err := f.store.RevokeKey(context.Background(), id, f.now); err != nil {
		t.Fatal(err)
	}
	if w := f.do("Bearer " + key); w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}

func TestRequireLimitsRate(t *testing.T) {
	f := newFixture(t)
	_, key := f.machine(t, "one")
	_, second := f.machine(t, "two")
	forged := key[:12] + second[12:]
	for range 100 {
		// Requests that don't authenticate must not use the machine's allowance.
		f.do("Bearer " + forged)
	}
	for i := range 100 {
		if w := f.do("Bearer " + key); w.Code != http.StatusOK {
			t.Fatalf("request %d: status %d", i, w.Code)
		}
	}
	w := f.do("Bearer " + key)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("status %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := f.do("Bearer " + second); w.Code != http.StatusOK {
		t.Fatalf("other machine: status %d", w.Code)
	}
	f.now = f.now.Add(time.Second)
	for i := range 20 {
		if w := f.do("Bearer " + key); w.Code != http.StatusOK {
			t.Fatalf("after a second, request %d: status %d", i, w.Code)
		}
	}
	if w := f.do("Bearer " + key); w.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d", w.Code)
	}
}

type brokenStore struct{}

func (brokenStore) MachineByKeyPrefix(context.Context, string) (sqlite.MachineKey, error) {
	return sqlite.MachineKey{}, errors.New("disk on fire")
}

func TestRequireKeepsKeysOutOfLogs(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newFixture(t)
	_, key := f.machine(t, "one")
	f.do("Bearer " + key)
	f.do("Bearer " + key + "x")
	f.handler = f.wrap(brokenStore{})
	w := f.do("Bearer " + key)
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "fire") {
		t.Fatalf("status %d, body %q", w.Code, w.Body.String())
	}
	if !strings.Contains(log.String(), "disk on fire") {
		t.Error("the store error is not logged")
	}
	if strings.Contains(log.String(), key[3:11]) || strings.Contains(log.String(), key[12:]) {
		t.Errorf("key in the log: %s", log.String())
	}
}

func TestRequireBindsWritesToTheKey(t *testing.T) {
	f := newFixture(t)
	id, key := f.machine(t, "one")
	write := func(ctx context.Context) error {
		_, err := f.store.WithSession(ctx, id, "claude", "s1", true,
			func(s *domain.Session) ([]domain.Change, error) {
				s.StartedAt, s.State = f.now, domain.StateIdle

				return nil, nil
			})

		return err
	}
	var before, after error
	f.handler = Require(Config{
		Store: f.store, Clock: func() time.Time { return f.now },
		Attach: func(ctx context.Context, _ int64) context.Context { return ctx },
		Refuse: func(w http.ResponseWriter, status int, detail string) { http.Error(w, detail, status) },

		PerSecond: 1, Burst: 1,
	})(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		before = write(r.Context())
		// The key is replaced while the request is being served.
		_, prefix, hash, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.ReplaceKey(context.Background(), id, prefix, hash, f.now); err != nil {
			t.Fatal(err)
		}
		after = write(r.Context())
	}))
	f.do("Bearer " + key)
	if before != nil || !errors.Is(after, sqlite.ErrMachineRevoked) {
		t.Errorf("before %v, after %v", before, after)
	}
}
