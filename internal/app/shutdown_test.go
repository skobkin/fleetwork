package app_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"fleetwork/internal/api/ws"
	"fleetwork/internal/app"
)

// request is one whose body is still to come.
type request struct {
	conn   net.Conn
	reader *bufio.Reader
	body   string
}

// startRequest sends the head of a hook event and returns once the server is
// reading its body.
func (s *server) startRequest(key string) request {
	s.t.Helper()
	body := s.event("s1", "Stop")
	conn, err := (&net.Dialer{}).DialContext(s.t.Context(), "tcp", strings.TrimPrefix(s.url, "http://"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(waitFor)); err != nil {
		s.t.Fatal(err)
	}
	_, err = fmt.Fprintf(conn, "POST /hooks/v1/event HTTP/1.1\r\nHost: fleetwork\r\nAuthorization: Bearer %s\r\n"+
		"Content-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", key, len(body))
	if err != nil {
		s.t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	for _, want := range []string{"HTTP/1.1 100 Continue\r\n", "\r\n"} {
		if line, err := reader.ReadString('\n'); err != nil || line != want {
			s.t.Fatalf("got %q %v", line, err)
		}
	}

	return request{conn: conn, reader: reader, body: body}
}

// refused waits until the server accepts no new connections.
func (s *server) refused() {
	s.t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		conn, err := (&net.Dialer{}).DialContext(s.t.Context(), "tcp", strings.TrimPrefix(s.url, "http://"))
		if err != nil {
			return
		}
		_ = conn.Close()
		if time.Now().After(deadline) {
			s.t.Fatal("still accepting connections")
		}
		runtime.Gosched()
	}
}

// noGoroutinesBeyond waits for goroutines that are still ending.
func noGoroutinesBeyond(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			stacks := make([]byte, 1<<20)
			t.Fatalf("%d goroutines, %d before:\n%s", runtime.NumGoroutine(), before, stacks[:runtime.Stack(stacks, true)])
		}
		time.Sleep(time.Millisecond) // polls; nothing here waits out a timeout
	}
}

func TestShutdownFinishesRequests(t *testing.T) {
	before := runtime.NumGoroutine()
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	conn := s.dial()
	await(t, conn, "the snapshot", isSnapshot)
	running := s.startRequest(m.Key)

	s.stop()
	s.refused()
	if _, err := io.WriteString(running.conn, running.body); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(running.reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || !bytes.HasPrefix(reply, []byte("{")) {
		t.Fatalf("the running request: %d %s %v", res.StatusCode, reply, err)
	}
	s.shutdown()

	// The socket closes, but not as if the user had been signed out: the
	// browser is to reconnect.
	for {
		if _, err = read(t, conn); err != nil {
			break
		}
	}
	if websocket.CloseStatus(err) == ws.CloseSignedOut {
		t.Error("shutdown signed the browser out")
	}
	_ = conn.CloseNow()
	_ = running.conn.Close()
	s.transport.CloseIdleConnections()
	noGoroutinesBeyond(t, before)
}

func TestShutdownCutsOffStuckRequests(t *testing.T) {
	before := runtime.NumGoroutine()
	var handling atomic.Int32
	s := start(t, options{prepare: func(a *app.App) {
		app.SetDrainTimeout(a, 50*time.Millisecond)
		app.BeforeStoreClose(a, func() { handling.Store(int32(inStacks("ingest.New."))) })
	}})
	s.login()
	m := s.createMachine("laptop")
	stuck := s.startRequest(m.Key)
	if inStacks("ingest.New.") == 0 {
		t.Fatal("the request is not being handled")
	}
	s.shutdown() // fails the test if it waits for the body
	if n := handling.Load(); n != 0 {
		t.Errorf("the database was closed with %d requests running", n)
	}
	// Cut off: the server has closed the connection.
	if _, err := io.ReadAll(stuck.reader); err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection is still open")
	}
	_ = stuck.conn.Close()
	s.transport.CloseIdleConnections()
	noGoroutinesBeyond(t, before)
}
