package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	httpapi "fleetwork/internal/api/http"
	"fleetwork/internal/auth/machinekey"
	"fleetwork/internal/buildinfo"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/mcpserver"
	"fleetwork/internal/persistence/sqlite"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type server struct {
	path  string
	url   string
	store *sqlite.Store
	svc   *fleet.Service
}

func newServer(t *testing.T) *server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db")
	store, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	clock := func() time.Time { return now }
	svc := fleet.New(store, fleet.Config{IdleEnd: time.Hour, Retention: time.Hour}, clock, nil)
	s := &server{path: path, store: store, svc: svc}
	ts := httptest.NewServer(s.router(svc))
	t.Cleanup(ts.Close)
	s.url = ts.URL + "/mcp"

	return s
}

// router serves the tools of svc behind the machine authentication.
func (s *server) router(svc *fleet.Service) http.Handler {
	return httpapi.NewRouter(httpapi.Deps{
		RequireMachine: machinekey.Require(machinekey.Config{
			Store: s.store, Clock: func() time.Time { return now }, Attach: httpapi.WithMachine, Refuse: httpapi.WriteProblem,
			PerSecond: httpapi.RatePerSecond, Burst: httpapi.RateBurst,
		}),
		MCP: mcpserver.New(svc),
	})
}

// machine adds a machine with one session "s1" and returns its ID and key.
func (s *server) machine(t *testing.T, name string) (int64, string) {
	t.Helper()
	key, prefix, hash, err := machinekey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.store.CreateMachine(context.Background(), name, prefix, hash, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.HandleEvent(context.Background(), m.ID, hookproto.Event{
		V: hookproto.Version, Harness: hookproto.HarnessClaude, Event: hookproto.EventUserPromptSubmit,
		At: now, SessionID: "s1", CWD: "/src/app",
	}); err != nil {
		t.Fatal(err)
	}

	return m.ID, key
}

type withKey string

func (k withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(k))

	return http.DefaultTransport.RoundTrip(r)
}

func (s *server) connect(t *testing.T, key string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: s.url, HTTPClient: &http.Client{Transport: withKey(key)},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	return session
}

func call(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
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

func stamped(args map[string]any) map[string]any {
	args["_fw_session"], args["_fw_harness"] = "s1", "claude"

	return args
}

func with(args map[string]any, name string, value any) map[string]any {
	args[name] = value

	return args
}

func TestOnlyTheTwoTools(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	session := s.connect(t, key)
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"_fw_", "additionalProperties"} {
			if strings.Contains(string(schema), banned) {
				t.Errorf("%s: schema has %s", tool.Name, banned)
			}
		}
		if tool.OutputSchema != nil {
			t.Errorf("%s has an output schema", tool.Name)
		}
		// Without the hint, Claude Code asks before each call in plan mode.
		if a := tool.Annotations; a == nil || !a.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
		if tool.Meta["anthropic/alwaysLoad"] != true {
			t.Errorf("%s is not marked to load up front", tool.Name)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"plan_set", "plan_update"}) {
		t.Fatalf("tools %v", names)
	}
	// Every agent session pays for the definitions: about 450 tokens at most,
	// at 4 characters a token. _meta stays in the client.
	size := 0
	for _, tool := range res.Tools {
		b, err := json.Marshal(map[string]any{
			"name": tool.Name, "description": tool.Description, "input_schema": tool.InputSchema,
		})
		if err != nil {
			t.Fatal(err)
		}
		size += len(b)
	}
	t.Logf("tool definitions: %d characters", size)
	if size > 1800 {
		t.Errorf("tool definitions take %d characters", size)
	}
	caps, err := json.Marshal(session.InitializeResult().Capabilities)
	if err != nil || string(caps) != `{"tools":{}}` {
		t.Errorf("capabilities %s %v", caps, err)
	}
}

func TestPlanTools(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	session := s.connect(t, key)

	text, isError := call(t, session, "plan_set", stamped(map[string]any{
		"goal": "ship it", "items": []any{map[string]any{"id": "1", "text": "a"}, map[string]any{"text": "b", "status": "in_progress"}},
	}))
	if isError || text != "0/2 done. New: p1.1, p1.2" {
		t.Fatalf("%q %v", text, isError)
	}
	text, isError = call(t, session, "plan_update", stamped(map[string]any{
		"updates": []any{map[string]any{"id": "p1.1", "status": "done", "note": "ok"}},
		"add":     []any{map[string]any{"text": "c", "after_id": "p1.1"}},
	}))
	if isError || text != "1/3 done. New: p1.3" {
		t.Fatalf("%q %v", text, isError)
	}
	text, isError = call(t, session, "plan_update", stamped(map[string]any{
		"updates": []any{map[string]any{"id": "1", "status": "done"}},
	}))
	if !isError || !strings.Contains(text, "p1.1, p1.3, p1.2") {
		t.Fatalf("%q %v", text, isError)
	}
}

func TestRefusedCalls(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	otherID, otherKey := s.machine(t, "other-machine")
	session := s.connect(t, key)
	args := func() map[string]any {
		return map[string]any{"goal": "g", "items": []any{map[string]any{"text": "a"}}}
	}

	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no stamp":   {args(), "plugin is not active"},
		"no harness": {with(args(), "_fw_session", "s1"), "plugin is not active"},
		"sub-agent":  {with(stamped(args()), "_fw_agent", "a1"), "main agent owns the plan"},
		"unknown":    {with(stamped(args()), "_fw_session", "s9"), "does not know this session"},
		"bad type":   {stamped(map[string]any{"goal": 5}), "goal"},
		"no items":   {stamped(map[string]any{"goal": "g"}), "at least one item"},
		"bad stamp":  {with(stamped(args()), "_fw_agent", 7), "_fw_agent"},
	} {
		text, isError := call(t, session, "plan_set", tc.args)
		if !isError || !strings.Contains(text, tc.want) {
			t.Errorf("%s: %q %v", name, text, isError)
		}
		if strings.Contains(text, "other-machine") {
			t.Errorf("%s: names another machine", name)
		}
	}
	if text, isError := call(t, session, "plan_update", map[string]any{}); !isError || !strings.Contains(text, "plugin is not active") {
		t.Errorf("update: %q", text)
	}

	// The other machine writes to its own session of the same ID only.
	if text, isError := call(t, s.connect(t, otherKey), "plan_set", stamped(args())); isError {
		t.Fatal(text)
	}
	records, err := s.store.ActiveSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if (r.Plan != nil) != (r.MachineID == otherID) {
			t.Errorf("machine %d: plan %+v", r.MachineID, r.Plan)
		}
	}
}

func TestInternalErrorStaysInside(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	session := s.connect(t, key)
	// Break the storage of plans while keys still work.
	breakPlans(t, s)
	text, isError := call(t, session, "plan_set", stamped(map[string]any{"goal": "g", "items": []any{map[string]any{"text": "a"}}}))
	if !isError || strings.Contains(text, "plans") || strings.Contains(text, "SQL") {
		t.Errorf("%q %v", text, isError)
	}
}

type response struct {
	status int
	header http.Header
	body   string
}

// post sends one raw request the way a client behind a proxy would.
func (s *server) post(t *testing.T, key, body string, mutate ...func(*http.Request)) response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+key)
	for _, m := range mutate {
		m(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	return response{res.StatusCode, res.Header, string(b)}
}

// fleetwork-client doctor checks the key and compares versions with this.
func TestInitialize(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	for _, version := range []string{"2025-03-26", "2025-06-18", "2025-11-25"} {
		res := s.post(t, key, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+
			`","capabilities":{},"clientInfo":{"name":"doctor","version":"0.1.0"}}}`)
		var reply struct {
			Result struct {
				ProtocolVersion string             `json:"protocolVersion"`
				ServerInfo      mcp.Implementation `json:"serverInfo"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(res.body), &reply); err != nil {
			t.Fatalf("%s: %v in %q", version, err, res.body)
		}
		if res.status != http.StatusOK || res.header.Get("Content-Type") != "application/json" ||
			res.header.Get("Mcp-Session-Id") != "" {
			t.Errorf("%s: status %d, headers %v", version, res.status, res.header)
		}
		info := reply.Result.ServerInfo
		if info.Name != "fleetwork" || info.Version != buildinfo.Version || reply.Result.ProtocolVersion != version {
			t.Errorf("%s: %+v", version, reply.Result)
		}
	}
}

// A call needs no initialize and no session header, and neither a public Host
// on a loopback connection (a proxy on the same machine) nor an Origin matter.
func TestStatelessBehindProxy(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	res := s.post(t, key,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"plan_set","arguments":`+
			`{"goal":"g","items":[{"text":"a"}],"_fw_session":"s1","_fw_harness":"claude"}}}`,
		func(r *http.Request) {
			r.Host = "fw.example.com"
			r.Header.Set("Origin", "https://elsewhere.example")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("X-Forwarded-For", "203.0.113.5")
		})
	if res.status != http.StatusOK || !strings.Contains(res.body, "0/1 done") {
		t.Errorf("status %d, %q", res.status, res.body)
	}
}

func TestNeedsKey(t *testing.T) {
	s := newServer(t)
	if res := s.post(t, "nonsense", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.status != http.StatusUnauthorized {
		t.Errorf("status %d", res.status)
	}
}

// The stamp's JSON tags must be the names the client writes.
func TestStampNames(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	text, isError := call(t, s.connect(t, key), "plan_set", map[string]any{
		"goal": "g", "items": []any{map[string]any{"text": "a"}},
		hookproto.StampSession: "s1", hookproto.StampHarness: "claude", hookproto.StampAgent: "a1",
	})
	if !isError || !strings.Contains(text, "main agent") {
		t.Errorf("%q %v", text, isError)
	}
}

// A batch would run many writes on the one request that the rate limit counts.
func TestBatchRefused(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	message := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plan_set","arguments":` +
		`{"goal":"g","items":[{"text":"a"}],"_fw_session":"s1","_fw_harness":"claude"}}}`
	for _, version := range []string{"", "2025-03-26", "2025-06-18", "2025-11-25"} {
		for _, lead := range []string{"", " \r\n\t "} {
			res := s.post(t, key, lead+"["+message+","+strings.Replace(message, `"id":1`, `"id":2`, 1)+"]",
				func(r *http.Request) {
					if version != "" {
						r.Header.Set("Mcp-Protocol-Version", version)
					}
				})
			if res.status != http.StatusBadRequest {
				t.Errorf("version %q, lead %q: status %d, %q", version, lead, res.status, res.body)
			}
		}
	}
	s.noPlan(t)
}

func (s *server) noPlan(t *testing.T) {
	t.Helper()
	records, err := s.store.ActiveSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.Plan != nil {
			t.Errorf("a plan was saved: %+v", r.Plan)
		}
	}
}

// Only the first of several messages in one body may run.
func TestConcatenatedMessages(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	message := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plan_update","arguments":` +
		`{"add":[{"text":"a"}],"_fw_session":"s1","_fw_harness":"claude"}}}`
	if text, isError := call(t, s.connect(t, key), "plan_set",
		stamped(map[string]any{"goal": "g", "items": []any{map[string]any{"text": "a"}}})); isError {
		t.Fatal(text)
	}
	s.post(t, key, message+message+"\n"+message)
	records, err := s.store.ActiveSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(records[0].Plan.Items); n > 2 {
		t.Errorf("%d items", n)
	}
}

// The stamps count only under their exact names, whatever a model adds.
func TestLookalikeStamps(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	const plan = `"goal":"g","items":[{"text":"a"}]`
	const stamps = `"_fw_session":"s1","_fw_harness":"claude"`
	for name, args := range map[string]string{
		"long s":           stamps + `,"_fw_ſession":"s9"`,
		"capitals":         stamps + `,"_FW_AGENT":""`,
		"long s first":     `"_fw_ſession":"s1",` + stamps,
		"only a lookalike": `"_fw_ſession":"s1","_fw_harness":"claude"`,
		"escaped":          stamps + `,"_fw_\u017fession":"s9"`,
		"twice":            stamps + `,"_fw_session":"s1"`,
		"agent cleared":    stamps + `,"_fw_agent":"a1","_fw_agent":""`,
	} {
		res := s.post(t, key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plan_set","arguments":{`+
			plan+`,`+args+`}}}`)
		if res.status != http.StatusOK || !strings.Contains(res.body, `"isError":true`) {
			t.Errorf("%s: status %d, %q", name, res.status, res.body)
		}
	}
	s.noPlan(t)
}

// The SDK runs tools in its own goroutine, where a panic would end the process.
func TestPanicInTool(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	s := newServer(t)
	_, key := s.machine(t, "one")
	// Without a service the tool panics.
	ts := httptest.NewServer(s.router(nil))
	t.Cleanup(ts.Close)
	s.url = ts.URL + "/mcp"
	session := s.connect(t, key)
	for range 2 {
		text, isError := call(t, session, "plan_set",
			stamped(map[string]any{"goal": "SECRET", "items": []any{map[string]any{"text": "SECRET"}}}))
		if !isError || text != "Fleetwork could not save the plan." {
			t.Errorf("%q %v", text, isError)
		}
	}
	if !strings.Contains(logged.String(), "panic") || strings.Contains(logged.String(), "SECRET") {
		t.Errorf("log: %s", logged.String())
	}
}

func TestPlanToolsOverBudget(t *testing.T) {
	s := newServer(t)
	id, key := s.machine(t, "one")
	session := s.connect(t, key)
	args := func() map[string]any {
		return stamped(map[string]any{"goal": "g", "items": []any{map[string]any{"text": "a"}}})
	}
	if text, isError := call(t, session, "plan_set", args()); isError {
		t.Fatal(text)
	}
	// Leave less than one call's arguments.
	spent := 0
	for n := 20_000_000; n > 0; n /= 2 {
		if s.svc.SpendPlanBytes(id, n) == nil {
			spent += n
		}
	}
	if spent >= 20_000_000-20 {
		t.Errorf("the first call's arguments were not counted: %d left to spend", spent)
	}
	text, isError := call(t, session, "plan_set", args())
	if !isError || text != fleet.ErrPlanBudget.Error() {
		t.Errorf("%v %q", isError, text)
	}
}

func TestPlanToolsGoalAndKind(t *testing.T) {
	s := newServer(t)
	_, key := s.machine(t, "one")
	session := s.connect(t, key)

	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	const enum = `"kind":{"enum":["research","design","code","test","review","docs","release"],"type":"string"}`
	for _, tool := range res.Tools {
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if tool.Name == "plan_update" {
			want = 2
			if !strings.Contains(string(schema), `"goal":{"type":"string"}`) {
				t.Errorf("no goal: %s", schema)
			}
		}
		if got := strings.Count(string(schema), enum); got != want {
			t.Errorf("%s: kind %d times: %s", tool.Name, got, schema)
		}
	}

	// An unknown kind is no reason to refuse a call.
	text, isError := call(t, session, "plan_set", stamped(map[string]any{
		"goal": "ship it", "items": []any{map[string]any{"text": "a", "kind": "nonsense"}},
	}))
	if isError {
		t.Fatal(text)
	}
	text, isError = call(t, session, "plan_update", stamped(map[string]any{"goal": "ship more"}))
	if isError || text != "0/1 done" {
		t.Fatalf("%q %v", text, isError)
	}
}
