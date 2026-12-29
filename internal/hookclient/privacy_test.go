package hookclient

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"fleetwork/internal/hookproto"
)

func TestOnlyAllowlistedDataLeaves(t *testing.T) {
	allowed := map[string]bool{}
	for f := range reflect.TypeFor[hookproto.Event]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		allowed[name] = true
	}
	private := []string{
		"prompt", "tool_input", "tool_response", "last_assistant_message", "compact_summary",
		"transcript_path", "agent_transcript_path", "permission_suggestions", "background_tasks", "command_args",
	}
	for _, name := range fixtures(t) {
		t.Run(name, func(t *testing.T) {
			harness, file, _ := strings.Cut(name, "/")
			raw := fixture(t, harness, file)
			srv := newFakeServer(t)
			env := newTestEnv(t, srv.URL)
			env.run(t, harness, isPlanStart(t, raw), raw)
			if srv.count() != 1 {
				t.Fatalf("sent %d requests", srv.count())
			}
			body := string(srv.bodies[0])
			var sent map[string]any
			if err := json.Unmarshal(srv.bodies[0], &sent); err != nil {
				t.Fatal(err)
			}
			for k := range sent {
				// background_tasks is a count, checked by its type below.
				if !allowed[k] {
					t.Errorf("unexpected field %q", k)
				}
			}
			if n, ok := sent["background_tasks"]; ok {
				if _, number := n.(float64); !number {
					t.Errorf("background_tasks is %T", n)
				}
			}
			if strings.Contains(body, "SECRET-CONTENT") {
				t.Error("secret content was sent")
			}
			var input map[string]any
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			// Text that is also an allowlisted value, such as a session ID, may appear.
			public := publicValues(input, allowed)
			for _, k := range private {
				for _, s := range leaves(input[k]) {
					if len(s) < 6 || strings.Contains(strings.Join(public, "\n"), s) {
						continue
					}
					// Field names of the event don't count, only what they hold.
					for _, v := range leaves(sent) {
						if strings.Contains(v, s) {
							t.Errorf("%s value was sent: %.60q", k, s)
						}
					}
				}
			}
			if got := srv.auth[0]; got != "Bearer "+testKey {
				t.Errorf("authorization %q", got)
			}
		})
	}
}

// publicValues are the parts of a payload that may leave: the allowlisted
// fields, the command's name and the IDs of spawned and background agents.
func publicValues(input map[string]any, allowed map[string]bool) []string {
	var public []string
	for k, v := range input {
		if s, ok := v.(string); ok && (allowed[k] || k == "tool_name" || k == "hook_event_name" || k == "command_name") {
			public = append(public, s)
		}
	}
	if response, ok := input["tool_response"].(map[string]any); ok {
		if id, ok := response["agentId"].(string); ok {
			public = append(public, id)
		}
	}
	tasks, _ := input["background_tasks"].([]any)
	for _, task := range tasks {
		if m, ok := task.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				public = append(public, id)
			}
		}
	}

	return public
}

func leaves(v any) []string {
	var out []string
	switch v := v.(type) {
	case string:
		out = append(out, v)
	case []any:
		for _, x := range v {
			out = append(out, leaves(x)...)
		}
	case map[string]any:
		for _, x := range v {
			out = append(out, leaves(x)...)
		}
	}

	return out
}
