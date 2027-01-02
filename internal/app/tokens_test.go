package app_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"fleetwork/internal/api/ws"
	"fleetwork/internal/apidocs"
	"fleetwork/internal/contract"
	"fleetwork/internal/oastest"
)

func (s *server) createToken(name string) contract.APITokenSecret {
	s.t.Helper()
	var out contract.APITokenSecret
	s.ui("POST", "/api/v1/tokens", `{"name":"`+name+`"}`).into(s.t, http.StatusCreated, &out)

	return out
}

// appGet sends a request as an app does: a token and nothing else.
func (s *server) appGet(path, token string) response {
	s.t.Helper()

	return s.send(s.client, "GET", path, "", http.Header{"Authorization": {"Bearer " + token}})
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}

	return u
}

// appDial opens an app's live connection, which has no origin and no cookie.
func (s *server) appDial(header http.Header) (*websocket.Conn, int) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), waitFor)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, s.url+"/api/v1/ws", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: s.transport}, HTTPHeader: header,
	})
	status := 0
	if res != nil {
		status = res.StatusCode
		if res.Body != nil {
			_ = res.Body.Close()
		}
	}
	if err != nil {
		return nil, status
	}
	conn.SetReadLimit(1 << 20)
	s.t.Cleanup(func() { _ = conn.CloseNow() })

	return conn, status
}

func (s *server) appConnect(token string) *websocket.Conn {
	s.t.Helper()
	conn, status := s.appDial(http.Header{"Authorization": {"Bearer " + token}})
	if conn == nil {
		s.t.Fatalf("dial: %d", status)
	}
	await(s.t, conn, "the snapshot", isSnapshot)

	return conn
}

// closedWith reads until the connection ends and returns the close code.
func closedWith(t *testing.T, conn *websocket.Conn) websocket.StatusCode {
	t.Helper()
	for {
		if _, err := read(t, conn); err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

func TestAppFollowsTheSessions(t *testing.T) {
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	token := s.createToken("phone")
	conn := s.appConnect(token.Secret)
	s.hook(m.Key, "s1", "UserPromptSubmit")
	id := await(t, conn, "the session", func(m contract.WSMessage) bool { return m.Type == contract.TypeSession }).Session.ID

	var list contract.SessionList
	s.appGet("/api/v1/sessions", token.Secret).into(t, http.StatusOK, &list)
	if len(list.Sessions) != 1 || list.Sessions[0].ID != id {
		t.Errorf("%+v", list.Sessions)
	}
	s.appGet("/api/v1/sessions/"+strconv.FormatInt(id, 10), token.Secret).into(t, http.StatusOK, nil)
	s.appGet("/api/v1/me", token.Secret).into(t, http.StatusOK, nil)
	// A browser without an origin is still refused.
	cookie := s.browser.Jar.Cookies(mustURL(t, s.url))[0]
	if conn, status := s.appDial(http.Header{"Cookie": {cookie.String()}}); conn != nil || status != http.StatusForbidden {
		t.Errorf("cookie without origin: %d", status)
	}
	// A bad token is not made good by a cookie, nor is a machine key a token.
	both := http.Header{"Cookie": {cookie.String()}, "Origin": {s.url}, "Authorization": {"Bearer fwa_nonsense"}}
	if conn, status := s.appDial(both); conn != nil || status != http.StatusUnauthorized {
		t.Errorf("bad token beside a cookie: %d", status)
	}
	if conn, status := s.appDial(http.Header{"Authorization": {"Bearer " + m.Key}}); conn != nil || status != http.StatusForbidden {
		t.Errorf("machine key: %d", status)
	}
	// Nor is a token a machine key.
	s.agent("POST", "/hooks/v1/event", s.event("s1", "Stop"), token.Secret).into(t, http.StatusUnauthorized, nil)
	s.agent("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, token.Secret).into(t, http.StatusUnauthorized, nil)
	for _, path := range []string{"/api/", "/api/v1/openapi.yaml", "/api/assets/swagger-ui.css", "/api/v1/machines", "/api/v1/tokens"} {
		s.appGet(path, token.Secret).into(t, http.StatusUnauthorized, nil)
	}
}

func TestRevokingClosesTheAppsSocket(t *testing.T) {
	s := start(t, options{})
	s.login()
	token, other := s.createToken("phone"), s.createToken("tablet")
	conn, kept, browser := s.appConnect(token.Secret), s.appConnect(other.Secret), s.dial()
	s.ui("DELETE", "/api/v1/tokens/"+strconv.FormatInt(token.Token.ID, 10), "").into(t, http.StatusNoContent, nil)
	if code := closedWith(t, conn); code != ws.CloseSignedOut {
		t.Errorf("closed with %d", code)
	}
	s.appGet("/api/v1/me", token.Secret).into(t, http.StatusUnauthorized, nil)
	s.createMachine("laptop")
	for _, c := range []*websocket.Conn{kept, browser} {
		await(t, c, "the machines", func(m contract.WSMessage) bool { return m.Type == contract.TypeMachinesChanged })
	}
}

// Signing out ends the browser's connections, not the apps'.
func TestSignOutKeepsTheAppsSocket(t *testing.T) {
	s := start(t, options{})
	s.login()
	m := s.createMachine("laptop")
	conn, browser := s.appConnect(s.createToken("phone").Secret), s.dial()
	s.ui("POST", "/api/v1/logout", "").into(t, http.StatusNoContent, nil)
	if code := closedWith(t, browser); code != ws.CloseSignedOut {
		t.Errorf("browser closed with %d", code)
	}
	s.hook(m.Key, "s1", "UserPromptSubmit")
	await(t, conn, "the session", func(m contract.WSMessage) bool { return m.Type == contract.TypeSession })
}

func TestShutdownIsNoRevocation(t *testing.T) {
	s := start(t, options{})
	s.login()
	conn := s.appConnect(s.createToken("phone").Secret)
	closed := make(chan websocket.StatusCode, 1)
	go func() { closed <- closedWith(t, conn) }()
	s.shutdown()
	if code := <-closed; code == ws.CloseSignedOut {
		t.Error("the app is told that its token is gone")
	}
}

func TestTokensOutliveRestartAndPassword(t *testing.T) {
	db := dbPath(t)
	first := start(t, options{db: db})
	first.login()
	token := first.createToken("phone")
	first.shutdown()

	second := start(t, options{db: db, password: "another password"})
	second.appGet("/api/v1/me", token.Secret).into(t, http.StatusOK, nil)
	if !strings.HasPrefix(token.Secret, "fwa_") {
		t.Error("another form")
	}
}

// What the WebSocket library answers to a request that is no handshake.
func TestNoHandshakeIsDocumented(t *testing.T) {
	spec := oastest.Load(t, apidocs.Document())
	s := start(t, options{})
	s.login()
	token := s.createToken("phone").Secret
	upgrade := http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}}
	for name, c := range map[string]struct {
		header http.Header
		status int
	}{
		"a plain GET": {http.Header{}, http.StatusUpgradeRequired},
		"no version":  {upgrade, http.StatusBadRequest},
		"no key":      {http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Version": {"13"}}, http.StatusBadRequest},
	} {
		header := c.header.Clone()
		header.Set("Authorization", "Bearer "+token)
		got := s.send(s.client, "GET", "/api/v1/ws", "", header)
		if got.status != c.status {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
		spec.Check(t, "GET", "/api/v1/ws", got.status, got.header, got.body)
	}
}
