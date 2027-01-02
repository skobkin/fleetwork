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
	"runtime"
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
	after    func()                // runs after one session is read
	reads    int                   // snapshots read
}

func (f *faulty) afterRead(after func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.after = after
}

func (f *faulty) snapshots() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reads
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
	f.reads++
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

	out, err := f.Store.SessionRecord(ctx, id)
	f.mu.Lock()
	hook := f.after
	f.mu.Unlock()
	if hook != nil {
		hook()
	}

	return out, err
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
		// No request here brings a token, so all of them take the cookie's check.
		RequireUI: auth.Require, RequireReader: auth.Require, Login: auth.Login(), Logout: auth.Logout(), WS: s.hub,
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

// dialMute connects a client that never answers protocol pings.
func (s *setup) dialMute() *websocket.Conn {
	header := http.Header{"Origin": {origin}, "Cookie": {s.cookie.Name + "=" + s.cookie.Value}}
	conn, res, err := websocket.Dial(s.t.Context(), s.url+"/api/v1/ws", &websocket.DialOptions{
		HTTPHeader:     header,
		OnPingReceived: func(context.Context, []byte) bool { return false },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	if res.Body != nil {
		_ = res.Body.Close()
	}
	s.t.Cleanup(func() { _ = conn.CloseNow() })

	return conn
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
	closedByServer(t, conn)
}

func TestClose(t *testing.T) {
	s := newSetup(t)
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	s.hub.Close()
	closedByServer(t, conn)
	late := s.connect()
	if _, err := read(t, late); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Errorf("%v", err)
	}
}

func closedByServer(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	if m, err := read(t, conn); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("not closed: %+v %v", m, err)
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

// A pong that is slow to come must not hold up the changes.
func TestPongDoesNotBlockDelivery(t *testing.T) {
	s := newSetup(t)
	ticks := make(chan time.Time)
	ws.SetTicker(s.hub, func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} })
	ws.SetTimeout(s.hub, time.Minute)
	conn := s.dialMute()
	expect(t, conn, contract.TypeSnapshot)
	ticks <- now
	expect(t, conn, contract.TypePing)
	s.hub.MachinesChanged()
	expect(t, conn, contract.TypeMachinesChanged)
}

func TestMissingPongCloses(t *testing.T) {
	s := newSetup(t)
	ticks := make(chan time.Time)
	ws.SetTicker(s.hub, func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} })
	ws.SetTimeout(s.hub, 200*time.Millisecond)
	conn := s.dialMute()
	expect(t, conn, contract.TypeSnapshot)
	ticks <- now
	expect(t, conn, contract.TypePing)
	closedByServer(t, conn)
}

// A client that stops reading is cut off, not waited for.
func TestWriteTimeout(t *testing.T) {
	s := newSetup(t)
	ws.SetTimeout(s.hub, 200*time.Millisecond)
	big := sqlite.SessionRecord{MachineName: strings.Repeat("x", 32<<20)}
	big.ID, big.State = 1, domain.StateIdle
	s.store.big(&big)
	s.connect() // never reads
	waitFor(t, func() bool { return ws.Clients(s.hub) == 1 })
	s.hub.SessionChanged(big.ID)
	waitFor(t, func() bool { return ws.Clients(s.hub) == 0 })
}

func TestLeave(t *testing.T) {
	s := newSetup(t)
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	if n := ws.Clients(s.hub); n != 1 {
		t.Fatalf("%d clients", n)
	}
	_ = conn.CloseNow()
	waitFor(t, func() bool { return ws.Clients(s.hub) == 0 })
}

// The state is read under the lock that orders the messages; otherwise an
// older state could be sent after a newer one.
func TestChangesArriveInOrder(t *testing.T) {
	s := newSetup(t)
	id := s.event("one", "UserPromptSubmit")
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)

	read1, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.store.afterRead(func() {
		first := false
		once.Do(func() { first = true })
		if first {
			close(read1)
			<-resume
		}
	})
	var wg sync.WaitGroup
	wg.Go(func() { s.hub.SessionChanged(id) })
	<-read1
	s.event("one", "Stop")
	second := make(chan struct{})
	wg.Go(func() {
		s.hub.SessionChanged(id)
		close(second)
	})
	// A second change that is not held back would overtake the first now.
	select {
	case <-second:
	case <-time.After(200 * time.Millisecond):
	}
	close(resume)
	wg.Wait()
	for _, want := range []domain.State{domain.StateWorking, domain.StateIdle} {
		if m := expect(t, conn, contract.TypeSession); m.Session.State != want {
			t.Errorf("got %s, want %s", m.Session.State, want)
		}
	}
}

// Many browsers reconnecting at once must not read the database once each.
func TestSimultaneousJoinsShareASnapshot(t *testing.T) {
	s := newSetup(t)
	read1, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.store.set(func() {
		once.Do(func() {
			close(read1)
			<-resume
		})
	}, nil)
	const n = 10
	conns := make(chan *websocket.Conn, n)
	dial := func() {
		conn, _, err := s.dial(origin, s.cookie)
		if err != nil {
			t.Error(err)
		}
		conns <- conn
	}
	go dial()
	<-read1
	for range n - 1 {
		go dial()
	}
	waitFor(t, func() bool { return ws.Joining(s.hub) == n })
	close(resume)
	for range n {
		expect(t, <-conns, contract.TypeSnapshot)
	}
	if got := s.store.snapshots(); got != 1 {
		t.Errorf("%d reads", got)
	}
	// A later client reads again, and so does one after a change.
	expect(t, s.connect(), contract.TypeSnapshot)
	if got := s.store.snapshots(); got != 2 {
		t.Errorf("%d reads", got)
	}
}

// A snapshot read before a change must not be given to a client that joins
// after the change was announced.
func TestNoStaleSharedSnapshot(t *testing.T) {
	s := newSetup(t)
	reads := make(chan struct{})
	resume := make(chan struct{})
	var once sync.Once
	s.store.set(func() {
		once.Do(func() {
			close(reads)
			<-resume
		})
	}, nil)
	conns := make(chan *websocket.Conn, 2)
	dial := func() {
		conn, _, err := s.dial(origin, s.cookie)
		if err != nil {
			t.Error(err)
		}
		conns <- conn
	}
	go dial()
	<-reads
	id := s.event("new", "UserPromptSubmit")
	notified := make(chan struct{})
	go func() {
		s.hub.SessionChanged(id)
		close(notified)
	}()
	go dial()
	waitFor(t, func() bool { return ws.Joining(s.hub) == 2 })
	close(resume)
	<-notified
	for range 2 {
		// Either the snapshot has the session, or a change brings it.
		conn := <-conns
		if m := expect(t, conn, contract.TypeSnapshot); len(m.Sessions) == 0 {
			expect(t, conn, contract.TypeSession)
		}
	}
}

func TestSessionsChanged(t *testing.T) {
	s := newSetup(t)
	live, ended := s.event("live", "UserPromptSubmit"), s.event("ended", "SessionEnd")
	conn := s.connect()
	expect(t, conn, contract.TypeSnapshot)
	// A removal reported late must not hide a session that is back.
	s.hub.SessionsChanged([]int64{live, ended})
	if m := expect(t, conn, contract.TypeSession); m.Session.ID != live {
		t.Errorf("%+v", m.Session)
	}
	if m := expect(t, conn, contract.TypeSessionRemoved); m.ID != ended {
		t.Errorf("%+v", m)
	}
}

func TestLongListsDisconnect(t *testing.T) {
	for name, send := range map[string]func(*ws.Hub, []int64){
		"removed": (*ws.Hub).SessionsRemoved,
		"changed": (*ws.Hub).SessionsChanged,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			conn := s.connect()
			expect(t, conn, contract.TypeSnapshot)
			ids := make([]int64, 33)
			for i := range ids {
				ids[i] = int64(i + 100)
			}
			send(s.hub, ids[:32])
			for range 32 {
				expect(t, conn, contract.TypeSessionRemoved)
			}
			send(s.hub, ids)
			closedByServer(t, conn)
		})
	}
}

// Once the session has ended nothing more is sent, not even what was queued.
func TestNothingAfterSignOut(t *testing.T) {
	s := newSetup(t)
	signedOut := make(chan struct{})
	hub := ws.NewHub(s.store, origin, func(*http.Request) <-chan struct{} { return signedOut }, clock)
	server := httptest.NewServer(hub)
	defer server.Close()
	defer hub.Close()
	s.url = server.URL
	big := sqlite.SessionRecord{MachineName: strings.Repeat("x", 32<<20)}
	big.ID, big.State = 1, domain.StateIdle
	s.store.big(&big)
	conn := s.connect()
	conn.SetReadLimit(64 << 20)
	expect(t, conn, contract.TypeSnapshot)
	// The hub is stuck writing this while the rest queues up.
	hub.SessionChanged(big.ID)
	waitFor(t, func() bool { return ws.Queued(hub) == 0 })
	for range 5 {
		hub.MachinesChanged()
	}
	close(signedOut)
	// The big one arrives if it was being written already; the writer may also
	// have seen the sign-out first.
	m, err := read(t, conn)
	if err == nil && m.Type == contract.TypeSession {
		m, err = read(t, conn)
	}
	if websocket.CloseStatus(err) != ws.CloseSignedOut {
		t.Errorf("%s %v", m.Type, err)
	}
}
