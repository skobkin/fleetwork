package app_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/argon2"

	"fleetwork/internal/app"
	"fleetwork/internal/config"
	"fleetwork/internal/contract"
	"fleetwork/internal/hookproto"
)

const password = "correct horse"

// waitFor bounds what a test waits for, so that a fault fails and does not hang.
const waitFor = 10 * time.Second

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// phc hashes with parameters far too weak for anything but a test.
func phc(pw string) string {
	salt := []byte("0123456789abcdef")

	return fmt.Sprintf("$argon2id$v=19$m=8,t=1,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(argon2.IDKey([]byte(pw), salt, 1, 8, 1, 32)))
}

func dbPath(t *testing.T) string { return filepath.Join(t.TempDir(), "data", "fleetwork.db") }

func loadConfig(t *testing.T, url, db, pw string, env ...string) config.Config {
	t.Helper()
	cfg, err := config.Load(append(env, "FW_PUBLIC_URL="+url, "FW_PASSWORD_HASH="+phc(pw), "FW_DB_PATH="+db))
	if err != nil {
		t.Fatal(err)
	}

	return cfg
}

// server is a running application and a browser for it.
type server struct {
	t         *testing.T
	app       *app.App
	clock     *fakeClock
	url       string
	db        string
	client    *http.Client // closes with the test, so that nothing keeps a connection
	transport *http.Transport
	browser   *http.Client

	stop   context.CancelFunc
	served chan error
}

type options struct {
	db       string
	password string
	clock    *fakeClock
	env      []string       // further settings
	prepare  func(*app.App) // runs before serving
}

// start serves the application on a real listener.
func start(t *testing.T, o options) *server {
	t.Helper()
	if o.db == "" {
		o.db = dbPath(t)
	}
	if o.password == "" {
		o.password = password
	}
	if o.clock == nil {
		o.clock = newClock()
	}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	a, err := app.New(t.Context(), loadConfig(t, url, o.db, o.password, o.env...), o.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	if o.prepare != nil {
		o.prepare(a)
	}
	s := newServer(t, a, o.clock, url, o.db)
	ctx, cancel := context.WithCancel(context.Background())
	s.stop, s.served = cancel, make(chan error, 1)
	go func() { s.served <- a.Serve(ctx, l) }()
	t.Cleanup(s.shutdown)

	return s
}

func newServer(t *testing.T, a *app.App, clock *fakeClock, url, db string) *server {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)

	return &server{
		t: t, app: a, clock: clock, url: url, db: db, transport: transport,
		client:  &http.Client{Transport: transport, Timeout: waitFor},
		browser: &http.Client{Transport: transport, Timeout: waitFor, Jar: jar},
	}
}

// serveRecorded serves the application behind a handler of the test's own.
func serveRecorded(t *testing.T, wrap func(http.Handler) http.Handler) *server {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	url, db, clock := "http://"+ts.Listener.Addr().String(), dbPath(t), newClock()
	a, err := app.New(t.Context(), loadConfig(t, url, db, password), clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	ts.Config.Handler = wrap(a.Handler())
	ts.Start()
	a.Start(t.Context())
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
		ts.Close()
	})

	return newServer(t, a, clock, url, db)
}

// shutdown stops the server; it may be called again.
func (s *server) shutdown() {
	if s.stop == nil {
		return
	}
	s.stop()
	s.stop = nil
	select {
	case err := <-s.served:
		if err != nil {
			s.t.Error(err)
		}
	case <-time.After(waitFor):
		s.t.Fatal("the server did not shut down")
	}
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func (s *server) send(client *http.Client, method, path, body string, header http.Header) response {
	s.t.Helper()
	r, err := http.NewRequestWithContext(s.t.Context(), method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for name, values := range header {
		r.Header[name] = values
	}
	res, err := client.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	read, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}

	return response{status: res.StatusCode, header: res.Header, body: read}
}

// ui sends a request as the web interface does.
func (s *server) ui(method, path, body string) response {
	s.t.Helper()
	header := http.Header{"Origin": {s.url}}
	if body != "" {
		header.Set("Content-Type", "application/json")
	}

	return s.send(s.browser, method, path, body, header)
}

// agent sends a request with a machine key and nothing else.
func (s *server) agent(method, path, body, key string) response {
	s.t.Helper()
	header := http.Header{
		"Authorization": {"Bearer " + key},
		"Content-Type":  {"application/json"},
		"Accept":        {"application/json, text/event-stream"},
	}

	return s.send(s.client, method, path, body, header)
}

func (r response) into(t *testing.T, status int, v any) {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d: %s", r.status, status, r.body)
	}
	if v != nil {
		if err := json.Unmarshal(r.body, v); err != nil {
			t.Fatal(err)
		}
	}
}

func (s *server) login() {
	s.t.Helper()
	s.ui("POST", "/api/v1/login", `{"password":"`+password+`"}`).into(s.t, http.StatusNoContent, nil)
}

func (s *server) createMachine(name string) contract.MachineKey {
	s.t.Helper()
	var out contract.MachineKey
	s.ui("POST", "/api/v1/machines", `{"name":"`+name+`"}`).into(s.t, http.StatusCreated, &out)

	return out
}

func (s *server) event(session, name string) string {
	s.t.Helper()
	b, err := json.Marshal(hookproto.Event{
		V: hookproto.Version, ClientVersion: "v1.0.0", Harness: hookproto.HarnessClaude, Event: name,
		At: s.clock.Now(), SessionID: session, CWD: "/src/example", Project: "example",
	})
	if err != nil {
		s.t.Fatal(err)
	}

	return string(b)
}

// hook reports an event of a session.
func (s *server) hook(key, session, name string) {
	s.t.Helper()
	s.clock.Advance(time.Second)
	s.agent("POST", "/hooks/v1/event", s.event(session, name), key).into(s.t, http.StatusOK, nil)
}

type withKey struct {
	key  string
	next http.RoundTripper
}

func (k withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)

	return k.next.RoundTrip(r)
}

func (s *server) mcp(key string) *mcp.ClientSession {
	s.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(s.t.Context(), &mcp.StreamableClientTransport{
		Endpoint:   s.url + "/mcp",
		HTTPClient: &http.Client{Transport: withKey{key: key, next: s.transport}, Timeout: waitFor},
	}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = session.Close() })

	return session
}

// tool calls a plan tool and returns the reply and whether it was refused.
func tool(t *testing.T, session *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("content: %+v", res.Content)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content: %T", res.Content[0])
	}

	return text.Text, res.IsError
}

func planArgs(session, goal string) map[string]any {
	return map[string]any{
		"goal": goal, "items": []any{map[string]any{"text": "a"}, map[string]any{"text": "b"}},
		hookproto.StampSession: session, hookproto.StampHarness: hookproto.HarnessClaude,
	}
}

func (s *server) sessions(scope string) []contract.Summary {
	s.t.Helper()
	var out contract.SessionList
	s.ui("GET", "/api/v1/sessions?scope="+scope, "").into(s.t, http.StatusOK, &out)

	return out.Sessions
}

func (s *server) detail(id int64) contract.Detail {
	s.t.Helper()
	var out contract.Detail
	s.ui("GET", "/api/v1/sessions/"+strconv.FormatInt(id, 10), "").into(s.t, http.StatusOK, &out)

	return out
}

// dial opens the browser's live connection.
func (s *server) dial() *websocket.Conn {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), waitFor)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, s.url+"/api/v1/ws", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: s.transport, Jar: s.browser.Jar},
		HTTPHeader: http.Header{"Origin": {s.url}},
	})
	if err != nil {
		s.t.Fatal(err)
	}
	if res.Body != nil {
		_ = res.Body.Close()
	}
	conn.SetReadLimit(1 << 20)
	s.t.Cleanup(func() { _ = conn.CloseNow() })

	return conn
}

func read(t *testing.T, conn *websocket.Conn) (contract.WSMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	var m contract.WSMessage
	_, data, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}

	return m, json.Unmarshal(data, &m)
}

// await reads messages until one matches.
func await(t *testing.T, conn *websocket.Conn, what string, match func(contract.WSMessage) bool) contract.WSMessage {
	t.Helper()
	for {
		m, err := read(t, conn)
		if err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		if match(m) {
			return m
		}
	}
}

func isSnapshot(m contract.WSMessage) bool { return m.Type == contract.TypeSnapshot }
