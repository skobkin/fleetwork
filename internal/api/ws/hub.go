// Package ws pushes changes to the open web interfaces over WebSockets. The
// server only sends; a client that sends anything is disconnected.
package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/contract"
	"fleetwork/internal/domain"
	"fleetwork/internal/persistence/sqlite"
)

// CloseSignedOut is the close code of a connection whose UI session has ended or
// whose API token is revoked: the browser should show the login page, and an app
// check its token, instead of reconnecting.
const CloseSignedOut websocket.StatusCode = 4401

const (
	// queued is how many messages a client may fall behind before it is
	// dropped; reconnecting gives it a fresh snapshot.
	queued       = 64
	readLimit    = 512
	writeTimeout = 10 * time.Second
	storeTimeout = 5 * time.Second
	// pingInterval keeps a quiet connection visibly alive: the browser
	// reconnects after 70 s without a message.
	pingInterval = 25 * time.Second
)

// Store is what the hub reads.
type Store interface {
	ActiveSessions(ctx context.Context) ([]sqlite.SessionRecord, error)
	SessionRecord(ctx context.Context, id int64) (sqlite.SessionRecord, error)
}

type client struct {
	send chan []byte
	drop context.CancelFunc
}

// Hub sends every change to every connected client.
type Hub struct {
	store  Store
	clock  func() time.Time
	origin string
	watch  func(*http.Request) <-chan struct{}
	ticker func(time.Duration) (<-chan time.Time, func())

	timeout time.Duration // of a write and of a pong

	// joining counts the connections that want a snapshot. Those waiting
	// together share one.
	joining atomic.Int32

	// mu is held from reading the database until the message is queued, so
	// messages are queued in the order of the states they describe and none
	// falls between a snapshot and the changes after it.
	mu      sync.Mutex
	clients map[*client]struct{}
	closed  bool
	// snapshot is kept only while connections wait for it, and only until the
	// next change is announced.
	snapshot []byte
}

// NewHub returns a hub. origin is the public URL of the interface, and watch
// returns a channel that is closed when what let the request in ends: a UI
// session or an API token. The handler must sit behind that authentication.
func NewHub(
	store Store, origin string, watch func(*http.Request) <-chan struct{}, clock func() time.Time,
) *Hub {
	return &Hub{
		store: store, origin: origin, watch: watch, clock: clock,
		ticker: newTicker, timeout: writeTimeout, clients: map[*client]struct{}{},
	}
}

func newTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)

	return t.C, t.Stop
}

// ServeHTTP is GET /api/v1/ws.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A page of another site can make a browser send the cookie, but not an
	// API token, and an app has no origin to send.
	_, app := httpapi.APITokenFrom(r.Context())
	if origin := r.Header.Values("Origin"); !app && (len(origin) != 1 || origin[0] != h.origin) {
		httpapi.WriteProblem(w, http.StatusForbidden, "the origin is not allowed")

		return
	}
	signedOut := h.watch(r)
	// The origin is dealt with above, against the public URL; the library would
	// compare it with the Host header, which a proxy may change.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return // Accept has answered.
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(readLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Reads control frames; a data message closes the connection.
	gone := conn.CloseRead(context.WithoutCancel(ctx))

	c := &client{send: make(chan []byte, queued), drop: cancel}
	if err := h.join(c); err != nil {
		slog.Error("cannot send the snapshot", "error", err)
		_ = conn.Close(websocket.StatusInternalError, "internal error")

		return
	}
	defer h.leave(c)

	ticks, stop := h.ticker(pingInterval)
	defer stop()
	for {
		// Nothing more is sent once the session has ended.
		select {
		case <-signedOut:
			_ = conn.Close(CloseSignedOut, "signed out")

			return
		default:
		}
		select {
		case <-signedOut:
		case <-ctx.Done():
			return
		case <-gone.Done():
			return
		case message := <-c.send:
			select {
			case <-signedOut:
				continue
			default:
			}
			if h.write(ctx, conn, message) != nil {
				return
			}
		case <-ticks:
			if h.ping(ctx, conn) != nil {
				return
			}
			// Waiting for the pong must not hold up the changes.
			go h.expectPong(ctx, cancel, conn)
		}
	}
}

func (h *Hub) write(ctx context.Context, conn *websocket.Conn, message []byte) error {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()

	return conn.Write(ctx, websocket.MessageText, message)
}

// ping sends the message the browser waits for.
func (h *Hub) ping(ctx context.Context, conn *websocket.Conn) error {
	message, err := json.Marshal(contract.Ping(h.clock()))
	if err != nil {
		return err
	}

	return h.write(ctx, conn, message)
}

// expectPong checks that the other end still answers and ends the connection
// if it does not.
func (h *Hub) expectPong(ctx context.Context, end context.CancelFunc, conn *websocket.Conn) {
	pingCtx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	if conn.Ping(pingCtx) != nil {
		end()
	}
}

// join queues the snapshot and subscribes the client.
func (h *Hub) join(c *client) error {
	h.joining.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	// The last one waiting takes the snapshot with it.
	defer func() {
		if h.joining.Add(-1) == 0 {
			h.snapshot = nil
		}
	}()
	if h.closed {
		return errors.New("the hub is closed")
	}
	if h.snapshot == nil {
		message, err := h.readSnapshot()
		if err != nil {
			return err
		}
		h.snapshot = message
	}
	c.send <- h.snapshot
	h.clients[c] = struct{}{}

	return nil
}

func (h *Hub) readSnapshot() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	records, err := h.store.ActiveSessions(ctx)
	if err != nil {
		return nil, err
	}
	now := h.clock()
	sessions := make([]contract.Summary, 0, len(records))
	for _, rec := range records {
		sessions = append(sessions, contract.FromSession(rec, now))
	}

	return json.Marshal(contract.Snapshot(now, sessions))
}

func (h *Hub) leave(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}

// broadcast queues a message for every client and drops those that are too far
// behind. h.mu is held.
func (h *Hub) broadcast(m contract.WSMessage) {
	message, err := json.Marshal(m)
	if err != nil {
		slog.Error("cannot encode a live update", "error", err)
		h.dropAll()

		return
	}
	for c := range h.clients {
		select {
		case c.send <- message:
		default:
			slog.Warn("dropping a slow live client")
			h.drop(c)
		}
	}
}

func (h *Hub) drop(c *client) {
	delete(h.clients, c)
	c.drop()
}

func (h *Hub) dropAll() {
	for c := range h.clients {
		h.drop(c)
	}
}

// SessionChanged sends the session as it is now, or its removal if it is not
// active any more.
func (h *Hub) SessionChanged(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.changed(id)
}

// SessionsChanged is SessionChanged for several sessions at once.
func (h *Hub) SessionsChanged(ids []int64) {
	h.each(ids, h.changed)
}

// SessionsRemoved tells the clients that sessions have been deleted.
func (h *Hub) SessionsRemoved(ids []int64) {
	h.each(ids, func(id int64) {
		h.snapshot = nil
		h.broadcast(contract.SessionRemoved(id))
	})
}

// each sends the messages of a list of sessions. A long one would overflow the
// queues of healthy clients, so they are disconnected instead: the snapshot
// they get on reconnecting says the same.
func (h *Hub) each(ids []int64, send func(int64)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(ids) > queued/2 {
		h.snapshot = nil
		h.dropAll()

		return
	}
	for _, id := range ids {
		send(id)
	}
}

// changed sends one session. h.mu is held.
func (h *Hub) changed(id int64) {
	h.snapshot = nil
	if len(h.clients) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	rec, err := h.store.SessionRecord(ctx, id)
	switch {
	case errors.Is(err, sqlite.ErrNotFound):
		h.broadcast(contract.SessionRemoved(id))
	case err != nil:
		// A client that misses a change would show it wrong until it
		// reconnects, so make all of them do that now.
		slog.Error("cannot send a live update", "error", err)
		h.dropAll()
	case rec.State == domain.StateEnded:
		h.broadcast(contract.SessionRemoved(id))
	default:
		now := h.clock()
		h.broadcast(contract.SessionMessage(now, contract.FromSession(rec, now)))
	}
}

// MachinesChanged tells the clients to fetch the machines again.
func (h *Hub) MachinesChanged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcast(contract.MachinesChanged())
}

// Close disconnects all clients and refuses new ones.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	h.dropAll()
}
