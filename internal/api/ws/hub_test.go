package ws_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/argon2"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/api/ws"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/contract"
	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/persistence/sqlite"
)

const origin = "https://fw.example.com"

var now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func clock() time.Time { return now }

// faulty is a store whose reads can be delayed or made to fail.
type faulty struct {
	*sqlite.Store
	mu       sync.Mutex
	snapshot func() // runs after the sessions of a snapshot are read
	err      error
	record   *sqlite.SessionRecord // returned instead of the stored one
}

func (f *faulty) big(r *sqlite.SessionRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record = r
}

func (f *faulty) set(snapshot func(), err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot, f.err = snapshot, err
}

func (f *faulty) ActiveSessions(ctx context.Context) ([]sqlite.SessionRecord, error) {
	out, err := f.Store.ActiveSessions(ctx)
	f.mu.Lock()
	hook := f.snapshot
	f.mu.Unlock()
	if hook != nil {
		hook()
	}

	return out, err
}

func (f *faulty) SessionRecord(ctx context.Context, id int64) (sqlite.SessionRecord, error) {
	f.mu.Lock()
	err, record := f.err, f.record
	f.mu.Unlock()
	if record != nil {
		return *record, nil
	}
	if err != nil {
		return sqlite.SessionRecord{}, err
	}

	return f.Store.SessionRecord(ctx, id)
}

type setup struct {
	t       *testing.T
	store   *faulty
	machine int64
	auth    *ui.Auth
	hub     *ws.Hub
	url     string
	cookie  *http.Cookie
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "fw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m, err := db.CreateMachine(t.Context(), "laptop", "abcdefgh", [32]byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}
	salt := []byte("0123456789abcdef")
	hash, err := ui.ParseHash(fmt.Sprintf("$argon2id$v=19$m=8,t=1,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(argon2.IDKey([]byte("pw"), salt, 1, 8, 1, 32))))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := ui.New(t.Context(), db, ui.Config{
		PasswordHash: hash, PublicURL: origin, IdleTimeout: time.Hour, MaxAge: 2 * time.Hour,
	}, clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(auth.Close)
	s := &setup{t: t, store: &faulty{Store: db}, machine: m.ID, auth: auth}
	s.hub = ws.NewHub(s.store, origin, auth.WatchRequest, clock)
	router := httpapi.NewRouter(httpapi.Deps{
		RequireUI: auth.Require, Login: auth.Login(), Logout: auth.Logout(), WS: s.hub,
	})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	t.Cleanup(s.hub.Close)
	s.url = server.URL
	s.cookie = s.signIn()

	return s
}

func (s *setup) post(path, body string, cookie *http.Cookie) *http.Response {
	s.t.Helper()
	r, err := http.NewRequestWithContext(s.t.Context(), "POST", s.url+path, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	_ = res.Body.Close()

	return res
}

func (s *setup) signIn() *http.Cookie {
	res := s.post("/api/v1/login", `{"password":"pw"}`, nil) //nolint:bodyclose // post closes it.
	if res.StatusCode != 204 {
		s.t.Fatalf("login: %d", res.StatusCode)
	}

	return res.Cookies()[0]
}

func (s *setup) dial(from string, cookie *http.Cookie) (*websocket.Conn, int, error) {
	ctx, cancel := context.WithTimeout(s.t.Context(), 10*time.Second)
	defer cancel()
	header := http.Header{}
	if from != "" {
		header.Set("Origin", from)
	}
	if cookie != nil {
		header.Set("Cookie", cookie.Name+"="+cookie.Value)
	}
	conn, res, err := websocket.Dial(ctx, s.url+"/api/v1/ws", &websocket.DialOptions{HTTPHeader: header})
	status := 0
	if res != nil {
		status = res.StatusCode
		if res.Body != nil {
			_ = res.Body.Close()
		}
	}
	if conn != nil {
		conn.SetReadLimit(1 << 20)
		s.t.Cleanup(func() { _ = conn.CloseNow() })
	}

	return conn, status, err
}

func (s *setup) connect() *websocket.Conn {
	conn, status, err := s.dial(origin, s.cookie)
	if err != nil {
		s.t.Fatalf("dial: %d %v", status, err)
	}

	return conn
}

func read(t *testing.T, conn *websocket.Conn) (contract.WSMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var m contract.WSMessage
	_, data, err := conn.Read(ctx)
	if err != nil {
		return m, err
	}

	return m, json.Unmarshal(data, &m)
}

func expect(t *testing.T, conn *websocket.Conn, kind string) contract.WSMessage {
	t.Helper()
	m, err := read(t, conn)
	if err != nil || m.Type != kind {
		t.Fatalf("want %s, got %+v %v", kind, m, err)
	}

	return m
}

func (s *setup) event(session, name string) int64 {
	s.t.Helper()
	id, err := s.store.WithSession(context.Background(), s.machine, "claude", session, true,
		func(sess *domain.Session) ([]domain.Change, error) {
			_, changes := domain.ApplyEvent(sess, hookproto.Event{
				V: 1, Harness: "claude", Event: name, At: now, SessionID: session, CWD: "/src/app", Project: "app",
			}, now)

			return changes, nil
		})
	if err != nil {
		s.t.Error(err)
	}

	return id
}

func TestSnapshotThenChanges(t *testing.T) {
	s := newSetup(t)
	empty := s.connect()
	if m := expect(t, empty, contract.TypeSnapshot); m.Sessions == nil || len(m.Sessions) != 0 || !m.ServerTime.Equal(now) {
		t.Errorf("%+v", m)
	}
	id := s.event("one", "UserPromptSubmit")
	s.hub.SessionChanged(id)
	if m := expect(t, empty, contract.TypeSession); m.Session.ID != id || m.Session.State != domain.StateWorking {
		t.Errorf("%+v", m.Session)
	}
	second := s.connect()
	if m := expect(t, second, contract.TypeSnapshot); len(m.Sessions) != 1 || m.Sessions[0].Machine.Name != "laptop" {
		t.Errorf("%+v", m.Sessions)
	}
	s.hub.MachinesChanged()
	s.hub.SessionsRemoved([]int64{7, 8})
	for _, conn := range []*websocket.Conn{empty, second} {
		expect(t, conn, contract.TypeMachinesChanged)
		if a, b := expect(t, conn, contract.TypeSessionRemoved), expect(t, conn, contract.TypeSessionRemoved); a.ID != 7 || b.ID != 8 {
			t.Errorf("%d %d", a.ID, b.ID)
		}
	}
	// An ended session leaves the list, and so does a deleted one.
	s.event("one", "SessionEnd")
	s.hub.SessionChanged(id)
	s.hub.SessionChanged(999)
	if m := expect(t, empty, contract.TypeSessionRemoved); m.ID != id {
		t.Errorf("%+v", m)
	}
	if m := expect(t, empty, contract.TypeSessionRemoved); m.ID != 999 {
		t.Errorf("%+v", m)
	}
}

func TestNoChangeLostAroundTheSnapshot(t *testing.T) {
	s := newSetup(t)
	read1, resume := make(chan struct{}), make(chan struct{})
	s.store.set(func() { close(read1); <-resume }, nil)
	conns := make(chan *websocket.Conn)
	go func() {
		conn, _, err := s.dial(origin, s.cookie)
		if err != nil {
			t.Error(err)
		}
		conns <- conn
	}()
	<-read1
	// The session appears after the snapshot was read and before the client
	// is subscribed.
	id := s.event("late", "UserPromptSubmit")
	notified := make(chan struct{})
	go func() { s.hub.SessionChanged(id); close(notified) }()
	close(resume)
	conn := <-conns
	<-notified
	if m := expect(t, conn, contract.TypeSnapshot); len(m.Sessions) != 0 {
		t.Errorf("%+v", m.Sessions)
	}
	if m := expect(t, conn, contract.TypeSession); m.Session.ID != id {
		t.Errorf("%+v", m.Session)
	}
}

func TestSlowClientIsDropped(t *testing.T) {
	s := newSetup(t)
	slow := s.connect() // never reads until the end
	fast := s.connect()
	expect(t, fast, contract.TypeSnapshot)
	// Far more than the queue and the socket buffers hold, at the pace of the
	// client that does read.
	big := sqlite.SessionRecord{MachineName: strings.Repeat("x", 200<<10)}
	big.ID, big.State = 1, domain.StateIdle
	s.store.big(&big)
	const sent = 200
	for range sent {
		s.hub.SessionChanged(big.ID)
		expect(t, fast, contract.TypeSession)
	}
	got := 0
	for {
		if _, err := read(t, slow); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("the slow client is still connected")
			}

			break
		}
		got++
	}
	if got >= sent {
		t.Errorf("the slow client got all %d messages", got)
	}
}

func TestPing(t *testing.T) {
	s := newSetup(t)
	ticks := make(chan time.Time)
	asked := make(chan time.Duration, 1)
	stopped := make(chan struct{})
	ws.SetTicker(s.hub, func(d time.Duration) (<-chan time.Time, func()) {
		asked <- d

		return ticks, func() { close(stopped) }
	})
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	if d := <-asked; d != 25*time.Second {
		t.Errorf("every %v", d)
	}
	for range 2 {
		received := make(chan contract.WSMessage)
		// Reading also answers the protocol ping.
		go func() {
			m, err := read(t, conn)
			if err != nil {
				t.Error(err)
			}
			received <- m
		}()
		ticks <- now
		if m := <-received; m.Type != contract.TypePing || !m.ServerTime.Equal(now) {
			t.Errorf("%+v", m)
		}
	}
	_ = conn.CloseNow()
	<-stopped
}

func TestSignedOutSocketCloses(t *testing.T) {
	s := newSetup(t)
	other := s.signIn()
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	kept, _, err := s.dial(origin, other)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, kept, contract.TypeSnapshot)
	if res := s.post("/api/v1/logout", "", s.cookie); res.StatusCode != 204 { //nolint:bodyclose // As above.
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if _, err := read(t, conn); websocket.CloseStatus(err) != ws.CloseSignedOut {
		t.Errorf("%v", err)
	}
	s.hub.MachinesChanged()
	expect(t, kept, contract.TypeMachinesChanged)
}

func TestExpiredSocketCloses(t *testing.T) {
	s := newSetup(t)
	// The session is over when the watcher next looks.
	done := make(chan struct{})
	hub := ws.NewHub(s.store, origin, func(*http.Request) <-chan struct{} { return done }, clock)
	server := httptest.NewServer(hub)
	defer server.Close()
	defer hub.Close()
	s.url = strings.TrimSuffix(server.URL, "/")
	conn, _, err := s.dial(origin, nil)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, conn, contract.TypeSnapshot)
	close(done)
	if _, err := read(t, conn); websocket.CloseStatus(err) != ws.CloseSignedOut {
		t.Errorf("%v", err)
	}
}

func TestClientMessageCloses(t *testing.T) {
	s := newSetup(t)
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	if err := conn.Write(t.Context(), websocket.MessageText, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := read(t, conn); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("%v", err)
	}
}

func TestRefused(t *testing.T) {
	s := newSetup(t)
	for name, c := range map[string]struct {
		origin string
		cookie *http.Cookie
		status int
	}{
		"no origin": {"", s.cookie, 403},
		"foreign":   {"https://evil.example", s.cookie, 403},
		"no cookie": {origin, nil, 401},
	} {
		conn, status, err := s.dial(c.origin, c.cookie)
		if err == nil || conn != nil || status != c.status {
			t.Errorf("%s: %d %v", name, status, err)
		}
	}
	// The hub checks the origin itself too.
	w := httptest.NewRecorder()
	s.hub.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ws", nil))
	if w.Code != 403 {
		t.Errorf("%d", w.Code)
	}
}

func TestReadFailureDisconnects(t *testing.T) {
	s := newSetup(t)
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	s.store.set(nil, errors.New("disk"))
	s.hub.SessionChanged(1)
	if _, err := read(t, conn); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}

func TestClose(t *testing.T) {
	s := newSetup(t)
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	s.hub.Close()
	if _, err := read(t, conn); err == nil {
		t.Error("still open")
	}
	late := s.connect()
	if _, err := read(t, late); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Errorf("%v", err)
	}
}
