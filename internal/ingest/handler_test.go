package ingest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/ingest"
	"fleetwork/internal/persistence/sqlite"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type server struct {
	store   *sqlite.Store
	machine int64
	handler http.Handler
}

func newServer(t *testing.T) *server {
	t.Helper()
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m, err := store.CreateMachine(context.Background(), "one", "prefix", [32]byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}
	svc := fleet.New(store, fleet.Config{IdleEnd: time.Hour, Retention: time.Hour}, func() time.Time { return now }, nil)

	return &server{store: store, machine: m.ID, handler: ingest.New(svc, "1.2.3")}
}

func (s *server) post(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/hooks/v1/event", strings.NewReader(body))
	r = r.WithContext(httpapi.WithMachine(r.Context(), s.machine))
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)

	return w
}

func event(name string, mutate ...func(*hookproto.Event)) string {
	e := hookproto.Event{
		V: hookproto.Version, ClientVersion: "0.1.0", Harness: hookproto.HarnessCodex, Event: name,
		At: now, SessionID: "s1", CWD: "/src/app",
	}
	for _, m := range mutate {
		m(&e)
	}
	b, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}

	return string(b)
}

func TestReplies(t *testing.T) {
	s := newServer(t)
	w := s.post(t, event(hookproto.EventSessionStart))
	var reply hookproto.Reply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || reply.Context != domain.StartText || reply.ServerVersion != "1.2.3" || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, %q", w.Code, w.Body.String())
	}
	w = s.post(t, event(hookproto.EventUserPromptSubmit))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"server_version":"1.2.3"}` {
		t.Fatalf("status %d, %q", w.Code, w.Body.String())
	}
}

func TestToolEventsWithoutID(t *testing.T) {
	s := newServer(t)
	for _, name := range []string{hookproto.EventPreToolUse, hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure} {
		if w := s.post(t, event(name, func(e *hookproto.Event) { e.Tool = "Bash" })); w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, w.Code)
		}
	}
	records, err := s.store.ActiveSessions(context.Background())
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	if r := records[0]; r.ToolCalls != 2 || len(r.Tools) != 0 || r.State != domain.StateWorking {
		t.Errorf("%+v", r.Session)
	}
}

// 400 and 413 say this one event is bad; the client goes on sending others.
func TestBadEvents(t *testing.T) {
	s := newServer(t)
	for name, body := range map[string]string{
		"not JSON": "SECRET",
		"empty":    "",
		"bad time": `{"at":"SECRET"}`,
		"invalid":  event(hookproto.EventStop, func(e *hookproto.Event) { e.SessionID = "a SECRET" }),
	} {
		w := s.post(t, body)
		if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "SECRET") {
			t.Errorf("%s: status %d, %q", name, w.Code, w.Body.String())
		}
	}

	r := httptest.NewRequest(http.MethodPost, "/hooks/v1/event", strings.NewReader(event(hookproto.EventStop)))
	r = r.WithContext(httpapi.WithMachine(r.Context(), s.machine))
	w := httptest.NewRecorder()
	r.Body = http.MaxBytesReader(w, r.Body, 10)
	s.handler.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: status %d", w.Code)
	}
}

func TestFailures(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	t.Run("no machine", func(t *testing.T) {
		s := newServer(t)
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hooks/v1/event", strings.NewReader("{}")))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("status %d", w.Code)
		}
	})
	t.Run("revoked", func(t *testing.T) {
		s := newServer(t)
		if _, err := s.store.RevokeKey(context.Background(), s.machine, now); err != nil {
			t.Fatal(err)
		}
		if w := s.post(t, event(hookproto.EventStop)); w.Code != http.StatusUnauthorized {
			t.Errorf("status %d", w.Code)
		}
	})
	t.Run("too many sessions", func(t *testing.T) {
		s := newServer(t)
		for i := range sqlite.MaxOpenSessions {
			s.post(t, event(hookproto.EventSessionStart, func(e *hookproto.Event) { e.SessionID = strings.Repeat("x", 1+i%100) + string(rune('a'+i/100)) }))
		}
		// Only this session is refused, so the client must not pause.
		if w := s.post(t, event(hookproto.EventSessionStart)); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("status %d, %q", w.Code, w.Body.String())
		}
	})
	t.Run("storage", func(t *testing.T) {
		s := newServer(t)
		_ = s.store.Close()
		log.Reset()
		w := s.post(t, event(hookproto.EventStop, func(e *hookproto.Event) { e.CWD = "/home/SECRET" }))
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "closed") {
			t.Errorf("status %d, %q", w.Code, w.Body.String())
		}
		if !strings.Contains(log.String(), "closed") || strings.Contains(log.String(), "SECRET") {
			t.Errorf("log: %s", log.String())
		}
	})
}

// A refused registration is a fault of that one event: any other status would
// make the client hold back the events of the machine's other sessions.
func TestSessionBudgetAnswers422(t *testing.T) {
	s := newServer(t)
	end := func(id string) string {
		return event(hookproto.EventSessionEnd, func(e *hookproto.Event) { e.SessionID = id })
	}
	for i := range 1000 {
		if w := s.post(t, end(strconv.Itoa(i))); w.Code != http.StatusOK {
			t.Fatalf("session %d: %d", i, w.Code)
		}
	}
	w := s.post(t, end("late"))
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Retry-After") != "" {
		t.Errorf("%d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if w := s.post(t, end("1")); w.Code != http.StatusOK {
		t.Errorf("a known session: %d", w.Code)
	}
}
