package app_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookclient"
	"fleetwork/internal/hookproto"
)

// statuses records how the server answered the client's events.
type statuses struct {
	mu   sync.Mutex
	seen []int
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (s *statuses) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hooks/v1/event" {
			next.ServeHTTP(w, r)

			return
		}
		out := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(out, r)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = append(s.seen, out.status)
	})
}

func (s *statuses) all() []int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]int(nil), s.seen...)
}

// machineSetup is the environment of a configured fleetwork-client.
func machineSetup(t *testing.T, s *server, key string) hookclient.Env {
	t.Helper()
	home := t.TempDir()
	env := hookclient.Env{
		Getenv:  func(name string) string { return map[string]string{"HOME": home}[name] },
		Now:     s.clock.Now,
		Version: "v1.0.0",
	}
	if err := hookclient.Configure(env, s.url, key, nil); err != nil {
		t.Fatal(err)
	}

	return env
}

func recorded(t *testing.T, harness, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "hookclient", "testdata", harness, name+".json"))
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// hookRun is one harness session driven by recorded payloads.
type hookRun struct {
	t       *testing.T
	server  *server
	env     hookclient.Env
	harness string
	session string
}

// payload is a recorded one, moved into the run's session.
func (r hookRun) payload(name string, change map[string]any) []byte {
	r.t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(recorded(r.t, r.harness, name), &fields); err != nil {
		r.t.Fatal(err)
	}
	fields["session_id"] = r.session
	for k, v := range change {
		fields[k] = v
	}
	b, err := json.Marshal(fields)
	if err != nil {
		r.t.Fatal(err)
	}

	return b
}

func (r hookRun) hook(name string, plan bool, change map[string]any) []byte {
	r.t.Helper()
	r.server.clock.Advance(5 * time.Second)
	env := r.env
	env.PlanEntry = plan
	var out bytes.Buffer
	hookclient.Run(r.t.Context(), r.harness, bytes.NewReader(r.payload(name, change)), &out, env)

	return out.Bytes()
}

// expect checks the state the API shows after a step.
func (r hookRun) expect(step, scope string, state domain.State, subagents int) {
	r.t.Helper()
	for _, s := range r.server.sessions(scope) {
		if s.HarnessSessionID != r.session {
			continue
		}
		if s.State != state || len(s.Subagents) != subagents || s.Harness != r.harness || s.Project != "example" {
			r.t.Errorf("%s after %s: %s with %d sub-agents (%s, %s)",
				r.harness, step, s.State, len(s.Subagents), s.Harness, s.Project)
		}

		return
	}
	r.t.Errorf("%s after %s: no %s session", r.harness, step, scope)
}

// step runs a recorded hook and checks the state it leaves.
func (r hookRun) step(name string, state domain.State, subagents int) {
	r.t.Helper()
	r.hook(name, false, nil)
	r.expect(name, "active", state, subagents)
}

// stamped runs the hook of a plan tool and returns the input it sends on.
func (r hookRun) stamped(change map[string]any) map[string]any {
	r.t.Helper()
	var out struct {
		Specific struct {
			Permission string         `json:"permissionDecision"`
			Input      map[string]any `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	raw := r.hook("PreToolUse-plan", true, change)
	if err := json.Unmarshal(raw, &out); err != nil || out.Specific.Permission != "allow" {
		r.t.Fatalf("plan hook: %q %v", raw, err)
	}

	return out.Specific.Input
}

func TestHookClientAgainstServer(t *testing.T) {
	recording := &statuses{}
	s := serveRecorded(t, recording.wrap)
	s.login()
	m := s.createMachine("laptop")
	env := machineSetup(t, s, m.Key)
	agent := s.mcp(m.Key)

	for harness, asks := range map[string]string{
		hookproto.HarnessClaude: "PermissionRequest", hookproto.HarnessCodex: "PermissionRequest-plan",
	} {
		r := hookRun{t: t, server: s, env: env, harness: harness, session: "run-" + harness}
		r.step("SessionStart-startup", domain.StateIdle, 0)
		r.step("UserPromptSubmit", domain.StateWorking, 0)

		if text, refused := tool(t, agent, "plan_set", r.stamped(nil)); refused {
			t.Fatalf("%s: %s", harness, text)
		}
		r.step("PostToolUse-plan", domain.StateWorking, 0)
		r.step(asks, domain.StateWaiting, 0)
		if harness == hookproto.HarnessClaude {
			r.hook("PostToolUse", false, map[string]any{"tool_name": "Bash"})
		} else {
			r.hook("PostToolUse-plan", false, nil)
		}
		r.expect("the answer", "active", domain.StateWorking, 0)
		r.step("SubagentStart", domain.StateWorking, 1)
		r.step("SubagentStop", domain.StateWorking, 0)

		update := r.stamped(map[string]any{"tool_name": hookproto.ToolPlanUpdate, "tool_use_id": "update-1"})
		delete(update, "goal")
		delete(update, "items")
		update["updates"] = []any{map[string]any{"id": "p1.1", "status": "in_progress"}}
		if text, refused := tool(t, agent, "plan_update", update); refused {
			t.Fatalf("%s: %s", harness, text)
		}
		r.hook("PostToolUse-plan", false, map[string]any{"tool_name": hookproto.ToolPlanUpdate, "tool_use_id": "update-1"})

		// An item in progress blocks the stop, once.
		if out := r.hook("Stop", false, nil); !strings.Contains(string(out), `"decision":"block"`) {
			t.Errorf("%s: the stop was not blocked: %q", harness, out)
		}
		r.expect("a blocked Stop", "active", domain.StateWorking, 0)
		r.step("Stop-active", domain.StateIdle, 0)
		r.hook("SessionEnd", false, nil)
		r.expect("SessionEnd", "history", domain.StateEnded, 0)
	}

	for _, status := range recording.all() {
		if status != http.StatusOK {
			t.Errorf("an event was answered with %d", status)
		}
	}
}

func TestEveryRecordedPayloadIsAccepted(t *testing.T) {
	recording := &statuses{}
	s := serveRecorded(t, recording.wrap)
	s.login()
	env := machineSetup(t, s, s.createMachine("laptop").Key)
	files, err := filepath.Glob(filepath.Join("..", "hookclient", "testdata", "*", "*.json"))
	if err != nil || len(files) < 30 {
		t.Fatalf("expected the recorded payloads, got %d (%v)", len(files), err)
	}
	for _, file := range files {
		harness := filepath.Base(filepath.Dir(file))
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		raw := recorded(t, harness, name)
		var p struct {
			Event string `json:"hook_event_name"`
			Tool  string `json:"tool_name"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		env.PlanEntry = p.Event == hookproto.EventPreToolUse &&
			(p.Tool == hookproto.ToolPlanSet || p.Tool == hookproto.ToolPlanUpdate)
		s.clock.Advance(time.Second)
		hookclient.Run(t.Context(), harness, bytes.NewReader(raw), &bytes.Buffer{}, env)
	}
	got := recording.all()
	if len(got) != len(files) {
		t.Errorf("%d of %d payloads arrived", len(got), len(files))
	}
	for _, status := range got {
		if status != http.StatusOK {
			t.Errorf("an event was answered with %d", status)
		}
	}

	var out bytes.Buffer
	hookclient.Doctor(t.Context(), &out, env) // it fails on the harness setup, which is absent
	for _, line := range []string{"connected to " + s.url, "the key is accepted"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("doctor: %q lacks %q", out.String(), line)
		}
	}
}
