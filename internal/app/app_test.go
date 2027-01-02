package app_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"fleetwork/internal/apidocs"
	"fleetwork/internal/app"
	"fleetwork/internal/contract"
	"fleetwork/internal/domain"
	"fleetwork/internal/oastest"
	"fleetwork/internal/persistence/sqlite"
)

func TestAgentToBrowser(t *testing.T) {
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	s.hook(m.Key, "s1", "UserPromptSubmit")
	conn := s.dial()
	snapshot := await(t, conn, "the snapshot", isSnapshot)
	if len(snapshot.Sessions) != 1 || snapshot.Sessions[0].State != domain.StateWorking {
		t.Fatalf("snapshot: %+v", snapshot.Sessions)
	}

	if text, refused := tool(t, s.mcp(m.Key), "plan_set", planArgs("s1", "ship it")); refused {
		t.Fatal(text)
	}
	changed := await(t, conn, "the plan", func(m contract.WSMessage) bool {
		return m.Type == contract.TypeSession && m.Session.Goal != nil
	})
	if *changed.Session.Goal != "ship it" || changed.Session.Counts.Total != 2 {
		t.Fatalf("update: %+v", changed.Session)
	}
	listed := s.sessions("active")
	if len(listed) != 1 || listed[0].ID != changed.Session.ID || listed[0].Machine.Name != "laptop" {
		t.Fatalf("list: %+v", listed)
	}
	if d := s.detail(listed[0].ID); len(d.Plans) != 1 || len(d.Plans[0].Items) != 2 {
		t.Fatalf("detail: %+v", d.Plans)
	}

	s.ui("DELETE", "/api/v1/machines/"+strconv.FormatInt(m.Machine.ID, 10)+"/key", "").into(t, http.StatusNoContent, nil)
	s.agent("POST", "/hooks/v1/event", s.event("s1", "Stop"), m.Key).into(t, http.StatusUnauthorized, nil)
	s.agent("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, m.Key).into(t, http.StatusUnauthorized, nil)
	await(t, conn, "the removal", func(m contract.WSMessage) bool {
		return m.Type == contract.TypeSessionRemoved && m.ID == listed[0].ID
	})
}

func TestMachinesDoNotShareSessions(t *testing.T) {
	s := start(t, options{})
	s.login()
	a, b := s.createMachine("a"), s.createMachine("b")
	s.hook(a.Key, "same", "UserPromptSubmit")
	s.hook(a.Key, "only-a", "UserPromptSubmit")
	s.hook(b.Key, "same", "SessionStart")
	if got := len(s.sessions("active")); got != 3 {
		t.Fatalf("%d sessions", got)
	}

	if text, refused := tool(t, s.mcp(a.Key), "plan_set", planArgs("same", "of a")); refused {
		t.Fatal(text)
	}
	if text, refused := tool(t, s.mcp(b.Key), "plan_set", planArgs("only-a", "taken over")); !refused {
		t.Fatalf("b wrote to a session of a: %s", text)
	}
	if text, refused := tool(t, s.mcp(b.Key), "plan_set", planArgs("same", "of b")); refused {
		t.Fatal(text)
	}
	s.hook(b.Key, "same", "SessionEnd")

	for _, session := range s.sessions("active") {
		goal := ""
		if session.Goal != nil {
			goal = *session.Goal
		}
		want := map[string]string{"same": "of a", "only-a": ""}[session.HarnessSessionID]
		if session.Machine.Name != "a" || goal != want || session.State != domain.StateWorking {
			t.Errorf("session of a changed: %+v", session)
		}
	}
	history := s.sessions("history")
	if len(history) != 1 || history[0].Machine.Name != "b" || history[0].Goal == nil || *history[0].Goal != "of b" {
		t.Errorf("history: %+v", history)
	}
}

func TestSeparation(t *testing.T) {
	s := start(t, options{})
	for _, path := range []string{"/api/", "/api/v1/openapi.yaml", "/api/assets/swagger-ui.css", "/api/v1/me"} {
		s.ui("GET", path, "").into(t, http.StatusUnauthorized, nil)
	}
	s.login()
	m := s.createMachine("laptop")
	event := s.event("s1", "SessionStart")
	s.ui("POST", "/hooks/v1/event", event).into(t, http.StatusUnauthorized, nil)
	s.ui("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).into(t, http.StatusUnauthorized, nil)
	for _, path := range []string{"/api/v1/me", "/api/v1/sessions", "/api/v1/machines", "/api/"} {
		s.agent("GET", path, "", m.Key).into(t, http.StatusUnauthorized, nil)
	}
	// The WebSocket asks for the origin first, which an agent doesn't send.
	s.agent("GET", "/api/v1/ws", "", m.Key).into(t, http.StatusForbidden, nil)
	// With the interface's origin the key still opens nothing.
	header := http.Header{"Authorization": {"Bearer " + m.Key}, "Origin": {s.url}}
	s.send(s.client, "GET", "/api/v1/ws", "", header).into(t, http.StatusUnauthorized, nil)
	s.send(s.client, "POST", "/api/v1/machines", `{"name":"x"}`, header).into(t, http.StatusUnauthorized, nil)
}

func TestRestart(t *testing.T) {
	db, clock := dbPath(t), newClock()
	first := start(t, options{db: db, clock: clock})
	first.login()
	m := first.createMachine("laptop")
	first.hook(m.Key, "s1", "UserPromptSubmit")
	if text, refused := tool(t, first.mcp(m.Key), "plan_set", planArgs("s1", "survive")); refused {
		t.Fatal(text)
	}
	first.shutdown()

	// The same browser visits the new process.
	restarted := func(pw string) *server {
		s := start(t, options{db: db, clock: clock, password: pw})
		jar := first.browser.Jar
		s.browser.Jar = jar

		return s
	}
	second := restarted(password)
	sessions := second.sessions("active")
	if len(sessions) != 1 || sessions[0].Goal == nil || *sessions[0].Goal != "survive" || sessions[0].Counts.Total != 2 {
		t.Fatalf("after the restart: %+v", sessions)
	}
	second.hook(m.Key, "s1", "Stop")
	second.shutdown()

	third := restarted("another password")
	third.ui("GET", "/api/v1/me", "").into(t, http.StatusUnauthorized, nil)
}

func TestEveryDocumentedRouteIsRouted(t *testing.T) {
	spec := oastest.Load(t, apidocs.Document())
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(apidocs.Document(), &doc); err != nil {
		t.Fatal(err)
	}
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	s.hook(m.Key, "s1", "UserPromptSubmit")
	ids := map[string]string{
		"/api/v1/sessions/{id}":     strconv.FormatInt(s.sessions("active")[0].ID, 10),
		"/api/v1/machines/{id}/key": strconv.FormatInt(m.Machine.ID, 10),
		"/api/v1/machines/{id}":     strconv.FormatInt(m.Machine.ID, 10),
		"/api/v1/tokens/{id}":       strconv.FormatInt(s.createToken("phone").Token.ID, 10),
	}
	// In an order that leaves the key and the login usable while needed.
	requests := []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/healthz", "", 200},
		{"POST", "/hooks/v1/event", s.event("s1", "Stop"), 200},
		{"POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 200},
		{"POST", "/api/v1/login", `{"password":"` + password + `"}`, 204},
		{"GET", "/api/v1/me", "", 200},
		{"GET", "/api/v1/sessions", "", 200},
		{"GET", "/api/v1/sessions/{id}", "", 200},
		{"GET", "/api/v1/machines", "", 200},
		{"POST", "/api/v1/machines", `{"name":"other"}`, 201},
		{"POST", "/api/v1/machines/{id}/key", "", 200},
		{"DELETE", "/api/v1/machines/{id}/key", "", 204},
		{"DELETE", "/api/v1/machines/{id}", "", 204},
		{"GET", "/api/v1/tokens", "", 200},
		{"POST", "/api/v1/tokens", `{"name":"tablet"}`, 201},
		{"DELETE", "/api/v1/tokens/{id}", "", 204},
		{"GET", "/api/", "", 200},
		{"GET", "/api/v1/openapi.yaml", "", 200},
		{"GET", "/api/v1/ws", "", 101},
		{"POST", "/api/v1/logout", "", 204},
	}
	covered := map[string]bool{}
	for _, r := range requests {
		covered[strings.ToLower(r.method)+" "+r.path] = true
		path := strings.ReplaceAll(r.path, "{id}", ids[r.path])
		if r.path == "/api/v1/ws" {
			s.dial() // it fails the test unless the route upgrades

			continue
		}
		var got response
		if r.path == "/hooks/v1/event" || r.path == "/mcp" {
			got = s.agent(r.method, path, r.body, m.Key)
		} else {
			got = s.ui(r.method, path, r.body)
		}
		if got.status != r.status {
			t.Errorf("%s %s: %d %s", r.method, r.path, got.status, got.body)

			continue
		}
		spec.Check(t, r.method, r.path, got.status, got.header, got.body)
	}
	for path, operations := range doc.Paths {
		for method := range operations {
			if method != "parameters" && !covered[method+" "+path] {
				t.Errorf("%s %s is documented but not requested here", method, path)
			}
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	s := start(t, options{})
	s.login()
	for _, path := range []string{
		"/", "/history", "/healthz", "/assets/none.js", "/api/", "/api/v1/openapi.yaml",
		"/api/assets/swagger-ui.css", "/api/v1/me", "/api/v1/nothing", "/mcp",
	} {
		got := s.ui("GET", path, "")
		csp := got.header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") ||
			strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if got.header.Get("X-Content-Type-Options") != "nosniff" || got.header.Get("Referrer-Policy") != "same-origin" ||
			got.header.Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %v", path, got.header)
		}
	}
}

func TestStartupErrors(t *testing.T) {
	ctx, clock := context.Background(), newClock()

	cfg := loadConfig(t, "https://fw.example.com", t.TempDir(), password) // a directory
	_, err := app.New(ctx, cfg, clock.Now)
	if err == nil || !strings.Contains(err.Error(), "FW_DB_PATH") || strings.Contains(err.Error(), cfg.DBPath) {
		t.Errorf("unusable database: %v", err)
	}

	// The login fails after the database has been opened.
	cfg = loadConfig(t, "https://fw.example.com", dbPath(t), password)
	cfg.PublicURL = ""
	if _, err := app.New(ctx, cfg, clock.Now); err == nil {
		t.Fatal("started without a public URL")
	}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		t.Fatal(err)
	}
	// SQLite removes its log when the last connection closes.
	if _, err := os.Stat(cfg.DBPath + "-wal"); !os.IsNotExist(err) {
		t.Errorf("the database was left open: %v", err)
	}
}

func TestCommandLineRevocation(t *testing.T) {
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	s.hook(m.Key, "s1", "UserPromptSubmit")
	conn := s.dial()
	id := await(t, conn, "the snapshot", isSnapshot).Sessions[0].ID
	if err := app.Sweep(t.Context(), s.app); err != nil {
		t.Fatal(err)
	}

	// What `fleetwork keys revoke` does, from its own connection.
	other, err := sqlite.Open(t.Context(), s.db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if _, err := other.RevokeKey(t.Context(), m.Machine.ID, s.clock.Now()); err != nil {
		t.Fatal(err)
	}
	s.agent("POST", "/hooks/v1/event", s.event("s1", "Stop"), m.Key).into(t, http.StatusUnauthorized, nil)
	if err := app.Sweep(t.Context(), s.app); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	await(t, conn, "the removal and the machines", func(m contract.WSMessage) bool {
		seen[m.Type] = seen[m.Type] || m.Type != contract.TypeSessionRemoved || m.ID == id

		return seen[contract.TypeSessionRemoved] && seen[contract.TypeMachinesChanged]
	})
}

// logged passes on the messages of the log.
type logged struct {
	slog.Handler
	messages chan string
}

func (l logged) Enabled(context.Context, slog.Level) bool { return true }

func (l logged) Handle(_ context.Context, r slog.Record) error {
	select {
	case l.messages <- r.Message:
	default:
	}

	return nil
}

func TestBackgroundPanic(t *testing.T) {
	messages := make(chan string, 1000)
	old := slog.Default()
	slog.SetDefault(slog.New(logged{Handler: slog.DiscardHandler, messages: messages}))
	t.Cleanup(func() { slog.SetDefault(old) })

	clock := newClock()
	url := "http://127.0.0.1:8080"
	var broken brokenClock
	broken.clock = clock
	a, err := app.New(t.Context(), loadConfig(t, url, dbPath(t), password), broken.Now)
	if err != nil {
		t.Fatal(err)
	}
	app.SetCleanupEvery(a, time.Millisecond)
	broken.set(true)
	a.Start(t.Context())
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})

	// The work of the sessions and of the logins panics, the latter again: it has
	// survived the first time.
	want := map[string]int{"prune sessions panicked": 1, "clean up logins panicked": 2}
	deadline := time.After(waitFor)
	for len(want) > 0 {
		select {
		case message := <-messages:
			// A missing entry reads as 0, so later ones delete nothing new.
			if want[message] <= 1 {
				delete(want, message)
			} else {
				want[message]--
			}
		case <-deadline:
			t.Fatalf("not logged: %v", want)
		}
	}
	broken.set(false)
}

func TestHSTSFollowsThePublicURL(t *testing.T) {
	for url, want := range map[string]string{"https://fw.example.com": "max-age=31536000", "http://127.0.0.1:8080": ""} {
		a, err := app.New(t.Context(), loadConfig(t, url, dbPath(t), password), time.Now)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Close() })
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/healthz", nil))
		if got := w.Header().Get("Strict-Transport-Security"); got != want {
			t.Errorf("%s: %q", url, got)
		}
	}
}
