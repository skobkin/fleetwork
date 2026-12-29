package hookclient

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// deadURL refuses connections.
func deadURL(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	_ = l.Close()

	return url
}

func quickly(t *testing.T, f func()) {
	t.Helper()
	start := time.Now()
	f()
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Errorf("took %s", d)
	}
}

func TestFailuresAreSilent(t *testing.T) {
	broken := func(status int, body string) func(*testing.T) *testEnv {
		return func(t *testing.T) *testEnv {
			srv := newFakeServer(t)
			srv.answer(status, body)

			return newTestEnv(t, srv.URL)
		}
	}
	cases := map[string]func(*testing.T) *testEnv{
		"server down":    func(t *testing.T) *testEnv { return newTestEnv(t, deadURL(t)) },
		"401":            broken(401, `{"context":"x"}`),
		"500":            broken(500, `{"context":"x"}`),
		"invalid JSON":   broken(200, `{"context":`),
		"not an object":  broken(200, `<html>`),
		"missing config": func(t *testing.T) *testEnv { return newTestEnv(t, "") },
		"broken config": func(t *testing.T) *testEnv {
			e := newTestEnv(t, "http://127.0.0.1:1")
			if err := os.WriteFile(ConfigPath(e.env()), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}

			return e
		},
		"slow server": func(t *testing.T) *testEnv {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(srv.Close)
			t.Cleanup(func() { close(release) })

			return newTestEnv(t, srv.URL)
		},
		"unreadable state directory": func(t *testing.T) *testEnv {
			e := newTestEnv(t, deadURL(t))
			// A file where the directory should be can be neither read nor written.
			if err := os.WriteFile(e.vars["XDG_STATE_HOME"], nil, 0o600); err != nil {
				t.Fatal(err)
			}

			return e
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := setup(t)
			quickly(t, func() {
				if out := env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "SessionStart"})); out != "" {
					t.Errorf("output %q", out)
				}
			})
		})
	}
}

func TestStdinThatNeverEnds(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, "http://127.0.0.1:1")
	r, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	var out bytes.Buffer
	quickly(t, func() {
		if code := Run(context.Background(), "claude", r, &out, env.env()); code != 0 || out.Len() != 0 {
			t.Errorf("code %d, output %q", code, out.String())
		}
	})
}

func TestStampIsWrittenWhenTheServerIsDown(t *testing.T) {
	env := newTestEnv(t, deadURL(t))
	for range 2 {
		out := env.run(t, "codex", true, fixture(t, "codex", "PreToolUse-plan"))
		if !strings.Contains(out, `"permissionDecision":"allow"`) || !strings.Contains(out, "_fw_session") {
			t.Errorf("output %q", out)
		}
	}
}

func TestPauseAfterFailure(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	routine := []map[string]any{
		{"hook_event_name": "PreToolUse"},
		{"hook_event_name": "PostToolUse"},
		{"hook_event_name": "PostToolUseFailure"},
		{"hook_event_name": "PostToolUse", "tool_name": "Agent", "tool_response": map[string]any{"agentId": "a1", "status": "async_launched"}},
	}
	always := []map[string]any{
		{"hook_event_name": "Stop"},
		{"hook_event_name": "PermissionRequest"},
		{"hook_event_name": "UserPromptSubmit"},
		{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion"},
		{"hook_event_name": "PostToolUse", "tool_name": "mcp__fleetwork__plan_update"},
		{"hook_event_name": "PostToolUse", "tool_name": "SubagentHandback", "agent_id": "a1"},
		{"hook_event_name": "PostToolUse", "tool_name": "Agent", "tool_response": map[string]any{"agentId": "a1", "status": "completed"}},
	}
	fail := func() {
		srv.answer(500, "{}")
		env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
	}
	sent := func(fields map[string]any, plan bool) bool {
		before := srv.count()
		env.run(t, "claude", plan, payload(t, fields))

		return srv.count() > before
	}

	fail()
	for _, f := range routine {
		if sent(f, false) {
			t.Errorf("sent during the pause: %v", f)
		}
	}
	for _, f := range always {
		fail() // a success would end the pause
		if !sent(f, false) {
			t.Errorf("held back during the pause: %v", f)
		}
	}
	fail()
	if !sent(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "mcp__fleetwork__plan_set", "tool_input": map[string]any{}}, true) {
		t.Error("the plan tool hook was held back")
	}

	fail()
	env.advance(59 * time.Second)
	if sent(routine[0], false) {
		t.Error("the pause ended early")
	}
	env.advance(time.Second)
	if !sent(routine[0], false) {
		t.Error("the pause did not end")
	}

	// A success ends the pause.
	fail()
	srv.answer(200, "{}")
	env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
	if !sent(routine[1], false) {
		t.Error("still paused after a success")
	}

	// A refused event says nothing about the server's health.
	srv.answer(400, "{}")
	env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
	if !sent(routine[1], false) {
		t.Error("paused after a 400")
	}

	// A clock set back must not stretch the pause.
	fail()
	env.advance(-time.Hour)
	if !sent(routine[2], false) {
		t.Error("a pause from the future was honoured")
	}
}

func TestParallelProcessesShareThePause(t *testing.T) {
	srv := newFakeServer(t)
	srv.answer(500, "{}")
	env := newTestEnv(t, srv.URL)
	raw := payload(t, nil)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			e := env.env()
			var out bytes.Buffer
			Run(context.Background(), "claude", bytes.NewReader(raw), &out, e)
			if out.Len() != 0 {
				t.Error("output " + strconv.Itoa(i))
			}
		})
	}
	wg.Wait()
	before := srv.count()
	env.run(t, "claude", false, raw)
	if before == 0 || srv.count() != before {
		t.Errorf("pause not shared: %d then %d", before, srv.count())
	}
	// Only the pause file is kept, with no leftovers from the writers.
	files, err := os.ReadDir(filepath.Join(env.vars["XDG_STATE_HOME"], "fleetwork"))
	if err != nil || len(files) != 1 {
		t.Errorf("state files: %v %v", files, err)
	}
}

func TestPauseFallsBackToTheRuntimeDirectory(t *testing.T) {
	var requests atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	env := newTestEnv(t, srv.URL)
	env.vars["XDG_RUNTIME_DIR"] = filepath.Join(env.home, "run")
	if err := os.WriteFile(env.vars["XDG_STATE_HOME"], nil, 0o600); err != nil {
		t.Fatal(err)
	}

	env.run(t, "claude", false, payload(t, nil))
	start := time.Now()
	env.run(t, "claude", false, payload(t, nil))
	if d := time.Since(start); d > time.Second || requests.Load() != 1 {
		t.Errorf("not paused: %s, %d requests", d, requests.Load())
	}
}

func TestSuccessEndsAPauseInTheRuntimeDirectory(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	env.vars["XDG_RUNTIME_DIR"] = filepath.Join(env.home, "run")
	if err := os.WriteFile(env.vars["XDG_STATE_HOME"], nil, 0o600); err != nil {
		t.Fatal(err)
	}
	srv.answer(500, "{}")
	env.run(t, "claude", false, fixture(t, "claude", "Stop"))
	srv.answer(200, "{}")
	env.run(t, "claude", false, fixture(t, "claude", "Stop"))
	before := srv.count()
	env.run(t, "claude", false, payload(t, nil))
	if srv.count() != before+1 {
		t.Error("still paused after a success")
	}
}

// The server refuses a new session over the daily budget with a 422; the other
// sessions of the machine go on reporting.
func TestRefusedSessionDoesNotHoldBackOthers(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(http.StatusUnprocessableEntity, `{"detail":"too many sessions today"}`)
	env.run(t, "claude", false, payload(t, map[string]any{"session_id": "new", "hook_event_name": "SessionStart"}))
	env.run(t, "claude", false, payload(t, map[string]any{"session_id": "new"}))
	srv.answer(http.StatusOK, "{}")
	before := srv.count()
	env.run(t, "claude", false, payload(t, map[string]any{"session_id": "old"}))
	if srv.count() != before+1 || srv.last(t).SessionID != "old" {
		t.Error("another session was held back")
	}
}
