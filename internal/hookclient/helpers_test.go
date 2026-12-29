package hookclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

const testKey = "fw_abcdefgh_SECRETKEYSECRETKEYSECRETKEY"

// fakeServer records what the client posts and answers with reply.
type fakeServer struct {
	*httptest.Server

	mu     sync.Mutex
	bodies [][]byte
	auth   []string
	status int
	reply  string
	seen   int // every request, whatever its path
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{status: http.StatusOK, reply: "{}"}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.seen++
		if r.Method != http.MethodPost || r.URL.Path != "/hooks/v1/event" {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		f.bodies = append(f.bodies, body)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.reply)
	}))
	t.Cleanup(f.Close)

	return f
}

func (f *fakeServer) answer(status int, reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.reply = status, reply
}

func (f *fakeServer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.bodies)
}

func (f *fakeServer) last(t *testing.T) hookproto.Event {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		t.Fatal("nothing was sent")
	}
	var e hookproto.Event
	if err := json.Unmarshal(f.bodies[len(f.bodies)-1], &e); err != nil {
		t.Fatal(err)
	}

	return e
}

func (f *fakeServer) hits() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.seen
}

// testEnv is an isolated user environment with a fake clock.
type testEnv struct {
	home string
	dir  string // the working directory
	vars map[string]string

	// What the update tests change.
	releases, executable string
	client               *http.Client
	start                func(exe, version string) error
	versionTimeout       time.Duration

	mu  sync.Mutex
	now time.Time
}

func newTestEnv(t *testing.T, url string) *testEnv {
	t.Helper()
	home := t.TempDir()
	e := &testEnv{
		home: home,
		dir:  home,
		now:  time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC),
		vars: map[string]string{
			"HOME":            home,
			"XDG_CONFIG_HOME": filepath.Join(home, "config"),
			"XDG_STATE_HOME":  filepath.Join(home, "state"),
		},
	}
	if url != "" {
		if err := SaveConfig(e.env(), Config{URL: url, Key: testKey}); err != nil {
			t.Fatal(err)
		}
	}

	return e
}

func (e *testEnv) env() Env {
	return Env{
		Getenv:     func(k string) string { return e.vars[k] },
		Version:    "v1.0.0",
		Dir:        e.dir,
		Releases:   e.releases,
		client:     e.client,
		executable: e.executable,
		start:      e.start,

		versionTimeout: e.versionTimeout,
		Now: func() time.Time {
			e.mu.Lock()
			defer e.mu.Unlock()

			return e.now
		},
	}
}

func (e *testEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *testEnv) run(t *testing.T, harness string, plan bool, payload []byte) string {
	t.Helper()
	env := e.env()
	env.PlanEntry = plan
	var out bytes.Buffer
	if code := Run(context.Background(), harness, bytes.NewReader(payload), &out, env); code != 0 {
		t.Fatalf("exit code %d", code)
	}

	return out.String()
}

func fixture(t *testing.T, harness, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", harness, name+".json"))
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// fixtures lists every recorded payload as "harness/name".
func fixtures(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "*", "*.json"))
	if err != nil || len(files) < 30 {
		t.Fatalf("expected the recorded payloads, got %d (%v)", len(files), err)
	}
	for i, f := range files {
		files[i] = strings.TrimSuffix(strings.TrimPrefix(f, "testdata/"), ".json")
	}

	return files
}

func payload(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	base := map[string]any{
		"session_id":      "s1",
		"cwd":             "/home/dev/src/example",
		"hook_event_name": "PostToolUse",
		"tool_name":       "Bash",
		"tool_use_id":     "t1",
	}
	for k, v := range fields {
		base[k] = v
	}
	b, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// isPlanStart reports whether a payload belongs to the synchronous plan entry.
func isPlanStart(t *testing.T, raw []byte) bool {
	t.Helper()
	var p struct {
		Event string `json:"hook_event_name"`
		Tool  string `json:"tool_name"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}

	return p.Event == "PreToolUse" && (p.Tool == hookproto.ToolPlanSet || p.Tool == hookproto.ToolPlanUpdate)
}
