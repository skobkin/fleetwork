package ws_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/api/ws"
	"fleetwork/internal/contract"
)

// An app has no origin to send; only the token's check can vouch for that.
func TestOriginIsNotAskedOfApps(t *testing.T) {
	s := newSetup(t)
	never := make(chan struct{})
	hub := ws.NewHub(s.store, origin, func(*http.Request) <-chan struct{} { return never }, clock)
	defer hub.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.ServeHTTP(w, r.WithContext(httpapi.WithAPIToken(context.WithoutCancel(r.Context()), 1)))
	}))
	defer server.Close()
	s.url = server.URL
	conn, status, err := s.dial("", nil)
	if err != nil {
		t.Fatalf("%d %v", status, err)
	}
	expect(t, conn, contract.TypeSnapshot)
}
