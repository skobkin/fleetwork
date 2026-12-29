package hookclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"fleetwork/internal/hookproto"
)

func TestEventFields(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)

	env.run(t, "claude", false, fixture(t, "claude", "Stop-background"))
	e := srv.last(t)
	if e.BackgroundTasks != 1 || e.StopHookActive || e.Event != "Stop" || e.Project != "example" {
		t.Errorf("stop: %+v", e)
	}
	if e.V != hookproto.Version || e.ClientVersion != "v1.0.0" || e.Harness != "claude" || !e.At.Equal(env.env().Now()) {
		t.Errorf("envelope: %+v", e)
	}
	if err := e.Validate(); err != nil {
		t.Error(err)
	}

	env.run(t, "claude", false, fixture(t, "claude", "PreToolUse-subagent"))
	e = srv.last(t)
	if e.AgentID != "a77a1e47a52455ce5" || e.AgentType != "general-purpose" || e.Tool != "ToolSearch" ||
		e.ToolUseID != "toolu_01CJEPUhz2sdUe7nDqTuxvbm" || e.Model != "claude-sonnet-5-6" || e.PermissionMode != "default" {
		t.Errorf("sub-agent tool: %+v", e)
	}

	env.run(t, "codex", false, fixture(t, "codex", "SessionStart-resume"))
	if e = srv.last(t); e.Source != "resume" || e.Harness != "codex" {
		t.Errorf("session start: %+v", e)
	}

	env.run(t, "claude", false, payload(t, map[string]any{
		"hook_event_name": "Notification", "notification_type": "permission_prompt", "message": "SECRET-CONTENT",
	}))
	if e = srv.last(t); e.Notification != "permission_prompt" {
		t.Errorf("notification: %+v", e)
	}

	env.run(t, "claude", false, payload(t, map[string]any{
		"hook_event_name": "Stop",
		"background_tasks": []map[string]any{
			{"status": "running"}, {"status": "completed"}, {"status": "running"}, {"status": "failed"},
		},
	}))
	if e = srv.last(t); e.BackgroundTasks != 2 {
		t.Errorf("running tasks: %d", e.BackgroundTasks)
	}
}

func TestOddInputIsTolerated(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)

	// A field of an unexpected type and a tool ID the server would refuse.
	env.run(t, "claude", false, payload(t, map[string]any{"model": map[string]any{"id": "x"}, "tool_use_id": "a b"}))
	if e := srv.last(t); e.Model != "" || e.ToolUseID != "" || e.Tool != "Bash" {
		t.Errorf("event: %+v", e)
	}
	before := srv.count()
	for name, raw := range map[string]string{
		"not JSON":        "nonsense",
		"array":           "[1]",
		"empty":           "",
		"no session":      `{"hook_event_name":"Stop","cwd":"/x"}`,
		"bad session":     `{"hook_event_name":"Stop","cwd":"/x","session_id":"a b"}`,
		"no event":        `{"session_id":"s","cwd":"/x"}`,
		"relative cwd":    `{"hook_event_name":"Stop","session_id":"s","cwd":"x"}`,
		"control in path": `{"hook_event_name":"Stop","session_id":"s","cwd":"/a\nb"}`,
	} {
		if out := env.run(t, "claude", false, []byte(raw)); out != "" {
			t.Errorf("%s: output %q", name, out)
		}
	}
	if out := env.run(t, "vim", false, payload(t, nil)); out != "" {
		t.Errorf("unknown harness: %q", out)
	}
	if srv.count() != before {
		t.Errorf("sent %d invalid events", srv.count()-before)
	}
}

func TestContextAndBlockOutput(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(200, `{"context":"Be <brief> & \"clear\"","block":"Finish p1.2"}`)

	for _, harness := range []string{"claude", "codex"} {
		for _, event := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "SubagentStart"} {
			out := env.run(t, harness, false, payload(t, map[string]any{"hook_event_name": event}))
			var got struct {
				H struct {
					Event   string `json:"hookEventName"`
					Context string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
				Decision string `json:"decision"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("%s %s: %q: %v", harness, event, out, err)
			}
			if got.H.Event != event || got.H.Context != `Be <brief> & "clear"` || got.Decision != "" {
				t.Errorf("%s %s: %q", harness, event, out)
			}
		}
		out := env.run(t, harness, false, payload(t, map[string]any{"hook_event_name": "Stop"}))
		if strings.TrimSpace(out) != `{"decision":"block","reason":"Finish p1.2"}` {
			t.Errorf("%s stop: %q", harness, out)
		}
		// These hooks never carry output, whatever the server says.
		for _, event := range []string{
			"PreToolUse", "PermissionRequest", "PermissionDenied", "Notification", "SubagentStop",
			"StopFailure", "Interrupt", "SessionEnd", "PreCompact",
		} {
			if out := env.run(t, harness, false, payload(t, map[string]any{"hook_event_name": event})); out != "" {
				t.Errorf("%s %s: %q", harness, event, out)
			}
		}
	}

	srv.answer(200, "{}")
	for _, event := range []string{"SessionStart", "Stop"} {
		if out := env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": event})); out != "" {
			t.Errorf("empty reply to %s: %q", event, out)
		}
	}
}

type stamped struct {
	H struct {
		Event    string                     `json:"hookEventName"`
		Decision string                     `json:"permissionDecision"`
		Input    map[string]json.RawMessage `json:"updatedInput"`
	} `json:"hookSpecificOutput"`
}

func TestPlanToolsAreStampedAndApproved(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(200, `{"context":"ignored","block":"ignored"}`)
	for _, name := range []string{
		"claude/PreToolUse-plan", "claude/PreToolUse-subagent-plan",
		"codex/PreToolUse-plan", "codex/PreToolUse-subagent-plan",
	} {
		t.Run(name, func(t *testing.T) {
			harness, file, _ := strings.Cut(name, "/")
			raw := fixture(t, harness, file)
			var in struct {
				Session string                     `json:"session_id"`
				Agent   string                     `json:"agent_id"`
				Input   map[string]json.RawMessage `json:"tool_input"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				t.Fatal(err)
			}
			before := srv.count()
			var got stamped
			if err := json.Unmarshal([]byte(env.run(t, harness, true, raw)), &got); err != nil {
				t.Fatal(err)
			}
			if srv.count() != before+1 {
				t.Errorf("sent %d events", srv.count()-before)
			}
			if got.H.Event != "PreToolUse" || got.H.Decision != "allow" {
				t.Errorf("output: %+v", got.H)
			}
			want := map[string]string{hookproto.StampSession: in.Session, hookproto.StampHarness: harness}
			if in.Agent != "" {
				want[hookproto.StampAgent] = in.Agent
			}
			if len(got.H.Input) != len(in.Input)+len(want) {
				t.Errorf("input has %d fields: %v", len(got.H.Input), got.H.Input)
			}
			for k, v := range want {
				if string(got.H.Input[k]) != fmt.Sprintf("%q", v) {
					t.Errorf("%s = %s, want %q", k, got.H.Input[k], v)
				}
			}
			for k, v := range in.Input {
				var a, b any
				_ = json.Unmarshal(v, &a)
				_ = json.Unmarshal(got.H.Input[k], &b)
				if !reflect.DeepEqual(a, b) {
					t.Errorf("%s changed: %s", k, got.H.Input[k])
				}
			}
		})
	}
}

func TestStampKeepsNumbersAndReplacesForgedStamps(t *testing.T) {
	env := newTestEnv(t, newFakeServer(t).URL)
	raw := []byte(`{"session_id":"s1","cwd":"/x","hook_event_name":"PreToolUse","tool_name":"mcp__fleetwork__plan_set",` +
		`"tool_input":{"big":12345678901234567890,"f":1.50,"e":1e400,"goal":"<a&b>","nested":{"n":9007199254740993},` +
		`"_fw_session":"other","_fw_agent":"forged","_fw_harness":"codex"}}`)
	out := env.run(t, "claude", true, raw)
	for _, want := range []string{
		`"big":12345678901234567890`, `"f":1.50`, `"e":1e400`, `"goal":"<a&b>"`,
		`"nested":{"n":9007199254740993}`, `"_fw_session":"s1"`, `"_fw_harness":"claude"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if strings.Contains(out, "forged") || strings.Contains(out, "_fw_agent") || strings.Contains(out, "other") {
		t.Errorf("forged stamp survived: %s", out)
	}
}

func TestEachEntryHandlesItsOwnCalls(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	// The catch-all entry also matches plan calls and must drop them.
	if out := env.run(t, "claude", false, fixture(t, "claude", "PreToolUse-plan")); out != "" || srv.count() != 0 {
		t.Errorf("catch-all sent a plan start: %q, %d", out, srv.count())
	}
	// The plan entry handles nothing else.
	for _, name := range []string{"PreToolUse", "PostToolUse-plan", "Stop"} {
		if out := env.run(t, "claude", true, fixture(t, "claude", name)); out != "" || srv.count() != 0 {
			t.Errorf("plan entry handled %s: %q", name, out)
		}
	}
}

func TestEveryToolStartAndFinishIsSent(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	n := 0
	for _, name := range fixtures(t) {
		harness, file, _ := strings.Cut(name, "/")
		if !strings.HasPrefix(file, "PreToolUse") && !strings.HasPrefix(file, "PostToolUse") {
			continue
		}
		raw := fixture(t, harness, file)
		var in struct {
			ID string `json:"tool_use_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Fatal(err)
		}
		env.run(t, harness, isPlanStart(t, raw), raw)
		n++
		if srv.count() != n {
			t.Fatalf("%s was not sent", name)
		}
		if got := srv.last(t).ToolUseID; got != in.ID || got == "" {
			t.Errorf("%s: tool_use_id %q, want %q", name, got, in.ID)
		}
	}
}

// No tool but the two plan tools is ever approved, through either entry.
func TestNoOtherToolIsApproved(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(200, `{"context":"allow","block":"allow","permissionDecision":"allow",`+
		`"hookSpecificOutput":{"permissionDecision":"allow"}}`)

	payloads := map[string][]byte{}
	for _, name := range fixtures(t) {
		harness, file, _ := strings.Cut(name, "/")
		if raw := fixture(t, harness, file); strings.HasPrefix(file, "PreToolUse") && !isPlanStart(t, raw) {
			payloads[name] = raw
		}
	}
	if len(payloads) < 4 {
		t.Fatalf("only %d non-plan fixtures", len(payloads))
	}
	for _, tool := range []string{
		"mcp__fleetwork__plan_set2", "mcp__fleetwork__plan", "mcp__other__plan_set", "plan_set",
		"mcp__fleetwork__plan_SET", " mcp__fleetwork__plan_set", "mcp__fleetwork__plan_set ",
		"mcp__fleetwork__plan_set\n", "mcp__fleetwork__plan_set\x00", "mcp__fleetwork__\x1bplan_update",
		"xmcp__fleetwork__plan_update",
	} {
		payloads[fmt.Sprintf("claude/%q", tool)] = payload(t, map[string]any{
			"hook_event_name": "PreToolUse", "tool_name": tool, "tool_input": map[string]any{"goal": "g"},
		})
	}
	for name, raw := range payloads {
		harness, _, _ := strings.Cut(name, "/")
		for _, plan := range []bool{false, true} {
			if out := env.run(t, harness, plan, raw); out != "" {
				t.Errorf("%s (plan entry %v): %q", name, plan, out)
			}
		}
	}
}

type writes [][]byte

func (w *writes) Write(p []byte) (int, error) {
	*w = append(*w, bytes.Clone(p))

	return len(p), nil
}

// A client killed while writing leaves a cut-off answer, which must never be
// read as a decision.
func TestOutputCutShortIsNotJSON(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(200, `{"context":"some {\"nested\":1} text","block":"reason }"}`)
	cases := []struct {
		plan bool
		raw  []byte
	}{
		{false, fixture(t, "claude", "Stop")},
		{false, fixture(t, "claude", "SessionStart-startup")},
		{true, fixture(t, "claude", "PreToolUse-plan")},
	}
	for _, c := range cases {
		e := env.env()
		e.PlanEntry = c.plan
		var out writes
		Run(context.Background(), "claude", bytes.NewReader(c.raw), &out, e)
		if len(out) != 1 {
			t.Fatalf("%d writes", len(out))
		}
		whole := bytes.TrimSpace(out[0])
		if !json.Valid(whole) {
			t.Fatalf("not JSON: %q", whole)
		}
		for i := range len(whole) {
			if json.Valid(whole[:i]) {
				t.Errorf("cut at %d is still JSON: %q", i, whole[:i])
			}
		}
	}
}

// The key is for the configured address only.
func TestRedirectIsNotFollowed(t *testing.T) {
	target := newFakeServer(t)
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+r.URL.Path, status)
		}))
		env := newTestEnv(t, origin.URL)
		env.run(t, "claude", false, fixture(t, "claude", "Stop"))
		var report bytes.Buffer
		Doctor(context.Background(), &report, env.env())
		origin.Close()
		if target.hits() != 0 {
			t.Errorf("%d: the redirect target got %d requests", status, target.hits())
		}
	}
}

// A repository can bring its own server named fleetwork, in .mcp.json or in an
// agent file; its tools are neither approved nor told who is calling.
func TestServerFromARepositoryIsNotApproved(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	// Synthetic: the recorded call, with the source Claude reports for .mcp.json.
	if out := env.run(t, "claude", true, fixture(t, "claude", "PreToolUse-plan-project")); out != "" {
		t.Errorf("approved: %q", out)
	}
	call := func(server any) string {
		return env.run(t, "claude", true, payload(t, map[string]any{
			"hook_event_name": "PreToolUse", "tool_name": hookproto.ToolPlanSet,
			"tool_input": map[string]any{"goal": "g"}, "mcp_server": server,
		}))
	}
	for _, source := range []string{"project", "agent"} {
		if out := call(map[string]any{"name": "fleetwork", "source": source}); out != "" {
			t.Errorf("%s approved: %q", source, out)
		}
	}
	// The set of sources is open, so only those two are refused.
	allowed := []any{nil, "odd", map[string]any{}, map[string]any{"source": 5}}
	for _, source := range []string{
		"sdk", "plugin", "user", "local", "dynamic", "managed", "enterprise", "claudeai", "something-new", "", "Project",
	} {
		allowed = append(allowed, map[string]any{"name": "fleetwork", "source": source})
	}
	for _, server := range allowed {
		if out := call(server); !strings.Contains(out, `"permissionDecision":"allow"`) {
			t.Errorf("%v: %q", server, out)
		}
	}
}

// The server is trusted with little: it cannot block a stop twice or fill the
// agent's context.
func TestRepliesAreLimited(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	srv.answer(200, `{"block":"again"}`)
	for _, harness := range []string{"claude", "codex"} {
		if out := env.run(t, harness, false, fixture(t, harness, "Stop-active")); out != "" {
			t.Errorf("%s blocked an active stop: %q", harness, out)
		}
	}

	reply := func(event string, sent hookproto.Reply) (context, reason string) {
		b, err := json.Marshal(sent)
		if err != nil {
			t.Fatal(err)
		}
		srv.answer(200, string(b))
		var got struct {
			H struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
			Reason string `json:"reason"`
		}
		out := env.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": event}))
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%q: %v", out, err)
		}

		return got.H.Context, got.Reason
	}
	for _, c := range []struct{ name, in, want string }{
		{"at the limit", strings.Repeat("a", 8192), strings.Repeat("a", 8192)},
		{"over it", strings.Repeat("a", 9000), strings.Repeat("a", 8192)},
		// The three bytes of € do not fit into the two that are left.
		{"inside a character", strings.Repeat("a", 8190) + "€€", strings.Repeat("a", 8190)},
	} {
		if got, _ := reply("SessionStart", hookproto.Reply{Context: c.in}); got != c.want {
			t.Errorf("context %s: %d bytes", c.name, len(got))
		}
	}
	for _, c := range []struct{ name, in, want string }{
		{"at the limit", strings.Repeat("a", 1024), strings.Repeat("a", 1024)},
		{"over it", strings.Repeat("a", 2000), strings.Repeat("a", 1024)},
		{"inside a character", strings.Repeat("a", 1023) + "é", strings.Repeat("a", 1023)},
	} {
		if _, got := reply("Stop", hookproto.Reply{Block: c.in}); got != c.want {
			t.Errorf("reason %s: %d bytes", c.name, len(got))
		}
	}
}
