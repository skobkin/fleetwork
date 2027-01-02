package apitoken_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/api/ws"
	"fleetwork/internal/auth/apitoken"
	"fleetwork/internal/contract"
	"fleetwork/internal/persistence/sqlite"
)

// dial opens an app's live connection and reads the snapshot.
func dial(t *testing.T, url, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, url+"/api/v1/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Body != nil {
		_ = res.Body.Close()
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	expect(t, conn, contract.TypeSnapshot)

	return conn
}

func message(t *testing.T, conn *websocket.Conn) (contract.WSMessage, error) {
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

func expect(t *testing.T, conn *websocket.Conn, kind string) {
	t.Helper()
	if m, err := message(t, conn); err != nil || m.Type != kind {
		t.Fatalf("want %s, got %+v %v", kind, m, err)
	}
}

// A real socket, whose request's context must last as long as the connection.
func TestRevocationElsewhereClosesTheSocket(t *testing.T) {
	f := newFixture(t)
	capture(t)
	apitoken.SetAfter(f.auth, func(time.Duration) <-chan time.Time { return time.After(5 * time.Millisecond) })
	hub := ws.NewHub(f.store.Store, "https://fw.example.com", f.auth.WatchRequest, func() time.Time { return f.now })
	refuse := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	}
	server := httptest.NewServer(httpapi.NewRouter(httpapi.Deps{RequireReader: f.auth.Or(refuse), WS: hub}))
	t.Cleanup(server.Close)
	t.Cleanup(hub.Close)
	id, token := f.token("phone")
	_, second := f.token("tablet")
	conn, kept := dial(t, server.URL, token), dial(t, server.URL, second)

	// Several rechecks fail and several succeed; neither ends a connection.
	for _, err := range []error{errors.New("disk on fire"), nil} {
		f.store.broken(err, nil, false)
		before, _ := f.store.counts()
		eventually(t, "the rechecks", func() bool {
			reads, _ := f.store.counts()

			return reads >= before+6
		})
		hub.MachinesChanged()
		expect(t, conn, contract.TypeMachinesChanged)
		expect(t, kept, contract.TypeMachinesChanged)
	}

	other, err := sqlite.Open(t.Context(), f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := other.DeleteAPIToken(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if m, err := message(t, conn); websocket.CloseStatus(err) != ws.CloseSignedOut {
		t.Errorf("%+v %v", m, err)
	}
	hub.MachinesChanged()
	expect(t, kept, contract.TypeMachinesChanged)
	_ = kept.CloseNow()
	eventually(t, "the watchers", func() bool { return apitoken.Watching(f.auth) == 0 })
}
