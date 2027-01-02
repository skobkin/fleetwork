package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/apidocs"
	"fleetwork/internal/auth/apitoken"
	"fleetwork/internal/auth/machinekey"
	"fleetwork/internal/auth/ui"
	"fleetwork/internal/contract"
	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/oastest"
	"fleetwork/internal/persistence/sqlite"
)

const origin = "https://fw.example.com"

type notes struct {
	changed  []int64
	removed  []int64
	machines int
}

func (n *notes) SessionChanged(id int64)     { n.changed = append(n.changed, id) }
func (n *notes) SessionsRemoved(ids []int64) { n.removed = append(n.removed, ids...) }
func (n *notes) SessionsChanged(ids []int64) { n.changed = append(n.changed, ids...) }
func (n *notes) MachinesChanged()            { n.machines++ }

type server struct {
	t       *testing.T
	handler http.Handler
	store   *sqlite.Store
	spec    *oastest.Spec
	notes   *notes
	cookie  *http.Cookie
	now     time.Time
}

func newServer(t *testing.T) *server {
	t.Helper()
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "fw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := &server{
		t: t, store: store, spec: oastest.Load(t, apidocs.Document()), notes: &notes{},
		now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
	clock := func() time.Time { return s.now }
	salt := []byte("0123456789abcdef")
	hash, err := ui.ParseHash(fmt.Sprintf("$argon2id$v=19$m=8,t=1,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(argon2.IDKey([]byte("pw"), salt, 1, 8, 1, 32))))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := ui.New(t.Context(), store, ui.Config{
		PasswordHash: hash, PublicURL: origin, IdleTimeout: 7 * 24 * time.Hour, MaxAge: 30 * 24 * time.Hour,
	}, clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(auth.Close)
	tokens := apitoken.New(store, clock)
	t.Cleanup(tokens.Close)
	s.handler = httpapi.NewRouter(httpapi.Deps{
		RequireUI: auth.Require, RequireReader: tokens.Or(auth.Require), Login: auth.Login(), Logout: auth.Logout(),
		API: httpapi.NewAPI(httpapi.APIConfig{
			Store: store, Notify: s.notes, Clock: clock, NewKey: machinekey.Generate,
			NewToken: apitoken.Generate, Tokens: tokens,
			Sessions: fleet.New(store, fleet.Config{IdleEnd: time.Hour, Retention: time.Hour}, clock, s.notes),
			Version:  "v1.2.0", PublicURL: origin, RetentionDays: 30,
		}),
	})
	w := s.do("POST", "/api/v1/login", "/api/v1/login", `{"password":"pw"}`)
	if w.Code != 204 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	s.cookie = w.Result().Cookies()[0]
	if s.cookie.Name != "__Host-fleetwork" {
		t.Fatalf("cookie %s", s.cookie.Name)
	}

	return s
}

// do sends a request as the browser would and checks the response against the
// document; template is the path as written there.
func (s *server) do(method, template, path, body string, change ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, reader)
	r.Header.Set("Origin", origin)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if s.cookie != nil {
		r.AddCookie(s.cookie)
	}
	for _, f := range change {
		f(r)
	}
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)
	s.spec.Check(s.t, method, template, w.Code, w.Header(), w.Body.Bytes())

	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}

	return out
}

func (s *server) event(machine int64, session, name, version string) int64 {
	s.t.Helper()
	id, err := s.store.WithSession(s.t.Context(), machine, "claude", session, true,
		func(sess *domain.Session) ([]domain.Change, error) {
			_, changes := domain.ApplyEvent(sess, hookproto.Event{
				V: 1, ClientVersion: version, Harness: "claude", Event: name, At: s.now,
				SessionID: session, CWD: "/src/app", Project: "app",
			}, s.now)

			return changes, nil
		})
	if err != nil {
		s.t.Fatal(err)
	}

	return id
}

func (s *server) addMachine() contract.MachineKey {
	s.t.Helper()
	w := s.do("POST", "/api/v1/machines", "/api/v1/machines", `{"name":"laptop"}`)
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" {
		s.t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}

	return decode[contract.MachineKey](s.t, w)
}

// works reports whether the store still accepts the key.
func (s *server) works(key string) bool {
	prefix, hash, ok := machinekey.Split(key)
	if !ok {
		s.t.Fatalf("malformed key")
	}
	m, err := s.store.MachineByKeyPrefix(s.t.Context(), prefix)

	return err == nil && m.Hash == hash
}

func TestMe(t *testing.T) {
	s := newServer(t)
	me := decode[contract.Me](t, s.do("GET", "/api/v1/me", "/api/v1/me", ""))
	if me != (contract.Me{Version: "v1.2.0", PublicURL: origin, RetentionDays: 30}) {
		t.Errorf("%+v", me)
	}
}

func TestMachines(t *testing.T) {
	s := newServer(t)
	list := func() []contract.Machine {
		return decode[contract.MachineList](t, s.do("GET", "/api/v1/machines", "/api/v1/machines", "")).Machines
	}
	if got := list(); got == nil || len(got) != 0 {
		t.Errorf("%+v", got)
	}
	created := s.addMachine()
	if !s.works(created.Key) || created.Machine.Name != "laptop" || created.Machine.KeyPrefix == nil || s.notes.machines != 1 {
		t.Errorf("%+v %d", created.Machine, s.notes.machines)
	}
	for body, status := range map[string]int{
		`{"name":"laptop"}`: 409, `{"name":" "}`: 400, `{"name":"a\nb"}`: 400, `{}`: 400, `nope`: 400,
		`{"name":"x","id":1}`: 400, `{"name":"x"}{}`: 400, `{"name":"` + strings.Repeat("a", 101) + `"}`: 400,
		`{"name":"` + strings.Repeat("a", 300<<10) + `"}`: 413,
	} {
		if w := s.do("POST", "/api/v1/machines", "/api/v1/machines", body); w.Code != status {
			t.Errorf("%.40s: %d", body, w.Code)
		}
	}
	plain := func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }
	if w := s.do("POST", "/api/v1/machines", "/api/v1/machines", `{"name":"x"}`, plain); w.Code != 400 {
		t.Errorf("content type: %d", w.Code)
	}

	id := created.Machine.ID
	path := "/api/v1/machines/" + strconv.FormatInt(id, 10) + "/key"
	w := s.do("POST", "/api/v1/machines/{id}/key", path, "")
	replaced := decode[contract.MachineKey](t, w)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || replaced.Key == created.Key {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if s.works(created.Key) || !s.works(replaced.Key) {
		t.Error("the old key still works, or the new one doesn't")
	}

	open := s.event(id, "one", "UserPromptSubmit", "v1.1.9")
	if err := s.store.TouchMachine(t.Context(), id, s.now, "v1.1.9"); err != nil {
		t.Fatal(err)
	}
	if m := list()[0]; !m.ClientOutdated || m.OpenSessions != 1 || m.LastUsedAt == nil {
		t.Errorf("%+v", m)
	}
	for version, outdated := range map[string]bool{
		"v1.2.0": false, "1.2.0": false, "v1.3.0": false, "1.1.0": true, "dev": false, "v0.9.0": true,
	} {
		if err := s.store.TouchMachine(t.Context(), id, s.now, version); err != nil {
			t.Fatal(err)
		}
		if m := list()[0]; m.ClientOutdated != outdated {
			t.Errorf("%s: %v", version, m.ClientOutdated)
		}
	}

	before := s.notes.machines
	if w := s.do("DELETE", "/api/v1/machines/{id}/key", path, ""); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	if s.works(replaced.Key) || !slices.Equal(s.notes.changed, []int64{open}) || s.notes.machines != before+1 {
		t.Errorf("%v %d", s.notes.changed, s.notes.machines)
	}
	if m := list()[0]; m.KeyPrefix != nil || m.RevokedAt == nil || m.OpenSessions != 0 {
		t.Errorf("%+v", m)
	}

	for _, id := range []string{"99", "0", "-1", "x"} {
		p := "/api/v1/machines/" + id + "/key"
		if w := s.do("POST", "/api/v1/machines/{id}/key", p, ""); w.Code != 404 {
			t.Errorf("replace %s: %d", id, w.Code)
		}
		if w := s.do("DELETE", "/api/v1/machines/{id}/key", p, ""); w.Code != 404 {
			t.Errorf("revoke %s: %d", id, w.Code)
		}
	}
}

func TestDeleteMachine(t *testing.T) {
	s := newServer(t)
	created := s.addMachine()
	id := created.Machine.ID
	open := s.event(id, "one", "UserPromptSubmit", "v1.2.0")
	over := s.event(id, "two", "UserPromptSubmit", "v1.2.0")
	s.event(id, "two", "SessionEnd", "v1.2.0")

	path := "/api/v1/machines/" + strconv.FormatInt(id, 10)
	before := s.notes.machines
	if w := s.do("DELETE", "/api/v1/machines/{id}", path, ""); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	slices.Sort(s.notes.removed)
	if s.works(created.Key) || !slices.Equal(s.notes.removed, []int64{open, over}) || s.notes.machines != before+1 {
		t.Errorf("removed %v, told of machines %d times", s.notes.removed, s.notes.machines-before)
	}
	list := decode[contract.MachineList](t, s.do("GET", "/api/v1/machines", "/api/v1/machines", ""))
	if len(list.Machines) != 0 {
		t.Errorf("%+v", list.Machines)
	}
	session := "/api/v1/sessions/" + strconv.FormatInt(over, 10)
	if w := s.do("GET", "/api/v1/sessions/{id}", session, ""); w.Code != 404 {
		t.Errorf("session: %d", w.Code)
	}
	for _, id := range []string{strconv.FormatInt(id, 10), "99", "0", "-1", "x"} {
		if w := s.do("DELETE", "/api/v1/machines/{id}", "/api/v1/machines/"+id, ""); w.Code != 404 {
			t.Errorf("delete %s: %d", id, w.Code)
		}
	}
}

func TestSessions(t *testing.T) {
	s := newServer(t)
	list := func(query string) contract.SessionList {
		w := s.do("GET", "/api/v1/sessions", "/api/v1/sessions"+query, "")
		if w.Code != 200 {
			t.Fatalf("%s: %d", query, w.Code)
		}

		return decode[contract.SessionList](t, w)
	}
	if got := list(""); got.Sessions == nil || len(got.Sessions) != 0 || got.NextBefore != nil {
		t.Errorf("%+v", got)
	}
	m := s.addMachine().Machine.ID
	var ids []int64
	for i := range 5 {
		ids = append(ids, s.event(m, "s"+strconv.Itoa(i), "UserPromptSubmit", "dev"))
	}
	if got := list("?scope=active"); len(got.Sessions) != 5 || got.NextBefore != nil || got.Sessions[0].Machine.Name != "laptop" {
		t.Errorf("%+v", got)
	}
	// End them in another order than they were created.
	ended := []int{2, 0, 4, 1}
	for _, i := range ended {
		s.now = s.now.Add(time.Second)
		s.event(m, "s"+strconv.Itoa(i), "SessionEnd", "dev")
	}
	if got := list(""); len(got.Sessions) != 1 || got.Sessions[0].ID != ids[3] {
		t.Errorf("%+v", got.Sessions)
	}
	var seen []int64
	query := "?scope=history&limit=2"
	for range 5 {
		page := list(query)
		for _, sess := range page.Sessions {
			seen = append(seen, sess.ID)
		}
		if page.NextBefore == nil {
			break
		}
		query = "?scope=history&limit=2&before=" + strconv.FormatInt(*page.NextBefore, 10)
	}
	if !slices.Equal(seen, []int64{ids[1], ids[4], ids[0], ids[2]}) {
		t.Errorf("history %v of %v", seen, ids)
	}
	if got := list("?scope=history"); len(got.Sessions) != 4 || got.NextBefore != nil {
		t.Errorf("%+v", got)
	}

	for _, q := range []string{"?scope=all", "?limit=0", "?limit=201", "?limit=x", "?before=-1", "?before=", "?scope=history&before=x"} {
		if w := s.do("GET", "/api/v1/sessions", "/api/v1/sessions"+q, ""); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}

	w := s.do("GET", "/api/v1/sessions/{id}", "/api/v1/sessions/"+strconv.FormatInt(ids[0], 10), "")
	if d := decode[contract.Detail](t, w); w.Code != 200 || d.ID != ids[0] || len(d.Events) == 0 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, id := range []string{"999", "0", "x"} {
		if w := s.do("GET", "/api/v1/sessions/{id}", "/api/v1/sessions/"+id, ""); w.Code != 404 {
			t.Errorf("%s: %d", id, w.Code)
		}
	}
}

func TestProtection(t *testing.T) {
	s := newServer(t)
	m := s.addMachine()
	path := "/api/v1/machines/" + strconv.FormatInt(m.Machine.ID, 10) + "/key"
	writes := []struct{ method, template, path, body string }{
		{"POST", "/api/v1/machines", "/api/v1/machines", `{"name":"x"}`},
		{"POST", "/api/v1/machines/{id}/key", path, ""},
		{"DELETE", "/api/v1/machines/{id}/key", path, ""},
		{"DELETE", "/api/v1/machines/{id}", strings.TrimSuffix(path, "/key"), ""},
		{"POST", "/api/v1/logout", "/api/v1/logout", ""},
	}
	for _, c := range writes {
		for _, value := range []string{"", "https://evil.example"} {
			foreign := func(r *http.Request) { r.Header.Set("Origin", value) }
			if w := s.do(c.method, c.template, c.path, c.body, foreign); w.Code != 403 {
				t.Errorf("%s %s from %q: %d", c.method, c.path, value, w.Code)
			}
		}
	}
	if !s.works(m.Key) {
		t.Error("a refused request changed the key")
	}
	// A machine key is no use to the web interface.
	cookie := s.cookie
	s.cookie = nil
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+m.Key) }
	for _, path := range []string{"/api/v1/me", "/api/v1/sessions", "/api/v1/machines"} {
		if w := s.do("GET", path, path, "", bearer); w.Code != 401 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	for _, c := range writes {
		if w := s.do(c.method, c.template, c.path, c.body); w.Code != 401 {
			t.Errorf("%s %s: %d", c.method, c.path, w.Code)
		}
	}
	s.cookie = cookie
	if w := s.do("POST", "/api/v1/logout", "/api/v1/logout", ""); w.Code != 204 {
		t.Errorf("logout: %d", w.Code)
	}
	if w := s.do("GET", "/api/v1/me", "/api/v1/me", ""); w.Code != 401 {
		t.Errorf("after logout: %d", w.Code)
	}
}

func TestStoreFailure(t *testing.T) {
	s := newServer(t)
	_ = s.store.Close()
	if w := s.do("GET", "/api/v1/me", "/api/v1/me", ""); w.Code != 500 || strings.Contains(w.Body.String(), "sql") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestNoKeyInLogs(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	s := newServer(t)
	created := s.addMachine()
	path := "/api/v1/machines/" + strconv.FormatInt(created.Machine.ID, 10) + "/key"
	replaced := decode[contract.MachineKey](t, s.do("POST", "/api/v1/machines/{id}/key", path, ""))
	s.do("POST", "/api/v1/machines", "/api/v1/machines", `{"name":"laptop"}`)
	s.do("DELETE", "/api/v1/machines/{id}/key", path, "")
	_ = s.store.Close()
	s.do("GET", "/api/v1/machines", "/api/v1/machines", "")

	for _, key := range []string{created.Key, replaced.Key} {
		secret := key[len(key)-43:]
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logged a key: %s", logs.String())
		}
	}
	if !strings.Contains(logs.String(), "machine key replaced") {
		t.Error("nothing was captured")
	}
}

func (s *server) addToken(name string) contract.APITokenSecret {
	s.t.Helper()
	w := s.do("POST", "/api/v1/tokens", "/api/v1/tokens", `{"name":"`+name+`"}`)
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" {
		s.t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}

	return decode[contract.APITokenSecret](s.t, w)
}

// asApp turns the browser's request into an app's.
func asApp(token string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Del("Origin")
		r.Header.Del("Cookie")
		r.Header.Set("Authorization", "Bearer "+token)
	}
}

func TestTokens(t *testing.T) {
	s := newServer(t)
	list := func() []contract.APIToken {
		return decode[contract.APITokenList](t, s.do("GET", "/api/v1/tokens", "/api/v1/tokens", "")).Tokens
	}
	if got := list(); got == nil || len(got) != 0 {
		t.Errorf("%+v", got)
	}
	created := s.addToken("phone")
	if created.Token.Name != "phone" || created.Secret[:13] != "fwa_"+created.Token.Prefix+"_" || created.Token.LastUsedAt != nil {
		t.Errorf("%+v", created.Token)
	}
	for body, status := range map[string]int{
		`{"name":"PHONE"}`: 409, `{"name":" "}`: 400, `{"name":"a\nb"}`: 400, `{}`: 400, `nope`: 400,
		`{"name":"x","id":1}`: 400, `{"name":"` + strings.Repeat("a", 101) + `"}`: 400,
		`{"name":"` + strings.Repeat("a", 300<<10) + `"}`: 413,
	} {
		if w := s.do("POST", "/api/v1/tokens", "/api/v1/tokens", body); w.Code != status {
			t.Errorf("%.40s: %d", body, w.Code)
		}
	}
	app := asApp(created.Secret)
	for _, path := range []string{"/api/v1/me", "/api/v1/sessions"} {
		if w := s.do("GET", path, path, "", app); w.Code != 200 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := s.do("GET", "/api/v1/sessions", "/api/v1/sessions?limit=0", "", app); w.Code != 400 {
		t.Errorf("%d", w.Code)
	}
	if w := s.do("GET", "/api/v1/sessions/{id}", "/api/v1/sessions/9", "", app); w.Code != 404 {
		t.Errorf("%d", w.Code)
	}
	if got := list(); len(got) != 1 || got[0].LastUsedAt == nil || !got[0].LastUsedAt.Equal(s.now) {
		t.Errorf("%+v", got)
	}

	if second := s.addToken("tablet"); second.Token.ID == created.Token.ID || second.Secret == created.Secret {
		t.Errorf("%+v", second.Token)
	}
	path := "/api/v1/tokens/" + strconv.FormatInt(created.Token.ID, 10)
	if w := s.do("DELETE", "/api/v1/tokens/{id}", path, ""); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := s.do("GET", "/api/v1/me", "/api/v1/me", "", app); w.Code != 401 || w.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("revoked: %d %v", w.Code, w.Header())
	}
	if got := list(); len(got) != 1 || got[0].Name != "tablet" {
		t.Errorf("%+v", got)
	}
	for _, id := range []string{strconv.FormatInt(created.Token.ID, 10), "99", "0", "-1", "x"} {
		if w := s.do("DELETE", "/api/v1/tokens/{id}", "/api/v1/tokens/"+id, ""); w.Code != 404 {
			t.Errorf("delete %s: %d", id, w.Code)
		}
	}
}

// Each route against each credential.
func TestWhoMayDoWhat(t *testing.T) {
	s := newServer(t)
	key := s.addMachine().Key
	token := s.addToken("phone").Secret
	path := func(template string) string { return strings.ReplaceAll(template, "{id}", "1") }
	for _, c := range []struct {
		method, template          string
		cookie, app, machine, bad int
	}{
		{"GET", "/api/v1/me", 200, 200, 401, 401},
		{"GET", "/api/v1/sessions", 200, 200, 401, 401},
		{"GET", "/api/v1/sessions/{id}", 404, 404, 401, 401},
		{"GET", "/api/v1/machines", 200, 401, 401, 401},
		{"GET", "/api/v1/tokens", 200, 401, 401, 401},
		// The origin is checked first, and an app sends none.
		{"POST", "/api/v1/tokens", 400, 403, 403, 403},
		{"DELETE", "/api/v1/tokens/{id}", 0, 403, 403, 403},
		{"POST", "/api/v1/machines", 400, 403, 403, 403},
		{"DELETE", "/api/v1/machines/{id}", 0, 403, 403, 403},
		{"POST", "/api/v1/logout", 0, 403, 403, 403},
	} {
		for who, credential := range map[string]struct {
			status int
			change []func(*http.Request)
		}{
			"cookie":    {c.cookie, nil},
			"app token": {c.app, []func(*http.Request){asApp(token)}},
			"machine":   {c.machine, []func(*http.Request){asApp(key)}},
			"bad token": {c.bad, []func(*http.Request){asApp("fwa_nonsense")}},
		} {
			if credential.status == 0 {
				continue // It would change what the next ones read.
			}
			if w := s.do(c.method, c.template, path(c.template), "", credential.change...); w.Code != credential.status {
				t.Errorf("%s %s with the %s: %d, want %d", c.method, c.template, who, w.Code, credential.status)
			}
		}
	}
}

// A proxy may add its own Authorization header; a bad token is not made good by
// a cookie.
func TestTokenBesideTheCookie(t *testing.T) {
	s := newServer(t)
	token := s.addToken("phone").Secret
	for name, c := range map[string]struct {
		headers []string
		status  int
	}{
		"a proxy's":   {[]string{"Basic dXNlcjpwYXNz"}, 200},
		"two headers": {[]string{"Bearer fwa_nonsense", "Bearer " + token}, 200},
		"bad token":   {[]string{"Bearer fwa_nonsense"}, 401},
		"lower case":  {[]string{"bearer " + token}, 200},
	} {
		w := s.do("GET", "/api/v1/me", "/api/v1/me", "", func(r *http.Request) { r.Header["Authorization"] = c.headers })
		if w.Code != c.status {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestTokenRate(t *testing.T) {
	s := newServer(t)
	token := s.addToken("phone").Secret
	for _, path := range []string{"/api/v1/me", "/api/v1/sessions", "/api/v1/sessions/{id}", "/api/v1/ws"} {
		s.now = s.now.Add(time.Minute)
		var w *httptest.ResponseRecorder
		for range httpapi.RateBurst + 1 {
			r := httptest.NewRequest("GET", strings.ReplaceAll(path, "{id}", "1"), nil)
			asApp(token)(r)
			w = httptest.NewRecorder()
			s.handler.ServeHTTP(w, r)
		}
		if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
			t.Errorf("%s: %d %v", path, w.Code, w.Header())
		}
		s.spec.Check(t, "GET", path, w.Code, w.Header(), w.Body.Bytes())
	}
}

// The real document must refuse a field it doesn't name, or the checks above
// prove nothing about new fields.
func TestUndocumentedFieldFails(t *testing.T) {
	spec := oastest.Load(t, apidocs.Document())
	probe := &testing.T{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		spec.Check(probe, "GET", "/api/v1/tokens", 200, http.Header{"Content-Type": {"application/json"}},
			[]byte(`{"tokens":[],"more":1}`))
	}()
	<-done
	if !probe.Failed() {
		t.Error("accepted")
	}
}

func TestTokenStaysOutOfLogsAndErrors(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	s := newServer(t)
	created := s.addToken("phone")
	var answers strings.Builder
	keep := func(w *httptest.ResponseRecorder) { answers.WriteString(w.Body.String()) }
	keep(s.do("POST", "/api/v1/tokens", "/api/v1/tokens", `{"name":"phone"}`))
	keep(s.do("GET", "/api/v1/tokens", "/api/v1/tokens", ""))
	keep(s.do("GET", "/api/v1/me", "/api/v1/me", "", asApp(created.Secret)))
	keep(s.do("GET", "/api/v1/me", "/api/v1/me", "", asApp(created.Secret+"x")))
	_ = s.store.Close()
	keep(s.do("GET", "/api/v1/me", "/api/v1/me", "", asApp(created.Secret)))

	secret := created.Secret[13:]
	if strings.Contains(logs.String(), secret) || strings.Contains(answers.String(), secret) {
		t.Errorf("the token is in the log or an answer:\n%s\n%s", logs.String(), answers.String())
	}
	if !strings.Contains(logs.String(), "API token added") || !strings.Contains(logs.String(), "look up API token") {
		t.Errorf("nothing was captured: %s", logs.String())
	}
}
