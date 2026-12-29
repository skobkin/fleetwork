package hookclient

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func built(t *testing.T, fields map[string]any) (e struct {
	PromptID, Command, SpawnedAgent string
	Report, Listed, Background      bool
	Agents                          []string
	Tasks                           int
}) {
	t.Helper()
	p, ok := parse(payload(t, fields))
	if !ok {
		t.Fatal("not parsed")
	}
	got := p.build("claude", "v1.0.0", time.Now())
	e.PromptID, e.Command, e.SpawnedAgent = got.PromptID, got.Command, got.SpawnedAgent
	e.Report, e.Listed, e.Background = got.Report, got.AgentsListed, got.SpawnedBackground
	e.Agents, e.Tasks = got.BackgroundAgents, got.BackgroundTasks

	return e
}

func TestPromptIDAndCommand(t *testing.T) {
	expansion := func(command any) map[string]any {
		return map[string]any{"hook_event_name": "UserPromptExpansion", "command_name": command, "prompt_id": "p-1"}
	}
	if got := built(t, expansion("code-review")); got.Command != "code-review" || got.PromptID != "p-1" {
		t.Errorf("%+v", got)
	}
	for _, bad := range []any{"", "/x", "two words", "a\nb", strings.Repeat("c", 65), 7} {
		if got := built(t, expansion(bad)); got.Command != "" {
			t.Errorf("%q: %q", bad, got.Command)
		}
	}
	// Only an expansion names a command.
	if got := built(t, map[string]any{"command_name": "x"}); got.Command != "" {
		t.Errorf("command %q", got.Command)
	}
	if got := built(t, map[string]any{"prompt_id": "a b"}); got.PromptID != "" {
		t.Errorf("prompt id %q", got.PromptID)
	}
}

func TestReport(t *testing.T) {
	for prompt, want := range map[string]bool{
		"<task-notification>\n<task-id>a1": true,
		" \n\t<agent-message from=\"a1\">": true,
		"<agent-message>":                  false,
		"fix <task-notification>":          false,
		"hello":                            false,
		"":                                 false,
	} {
		got := built(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": prompt})
		if got.Report != want {
			t.Errorf("%q: %v", prompt, got.Report)
		}
	}
	if built(t, map[string]any{"prompt": "<task-notification>"}).Report {
		t.Error("only a prompt is a report")
	}
}

func TestBackgroundAgents(t *testing.T) {
	task := func(id, kind, status string) map[string]any {
		return map[string]any{"id": id, "type": kind, "status": status, "description": "d"}
	}
	stop := func(tasks any) map[string]any {
		return map[string]any{"hook_event_name": "Stop", "background_tasks": tasks}
	}
	got := built(t, stop([]any{
		task("a1", "subagent", "running"), task("b1", "shell", "running"), task("a2", "subagent", "completed"),
		task("a3", "subagent", "running"),
	}))
	if !got.Listed || !slices.Equal(got.Agents, []string{"a1", "a3"}) || got.Tasks != 3 {
		t.Errorf("%+v", got)
	}
	if got := built(t, stop([]any{})); !got.Listed || len(got.Agents) != 0 {
		t.Errorf("empty: %+v", got)
	}
	many := make([]any, 65)
	for i := range many {
		many[i] = task(fmt.Sprintf("a%d", i), "subagent", "running")
	}
	if got := built(t, stop(many[:64])); !got.Listed || len(got.Agents) != 64 {
		t.Errorf("64: %v %d", got.Listed, len(got.Agents))
	}
	for name, tasks := range map[string]any{
		"null": nil, "object": map[string]any{}, "text": "none", "too many": many,
		"bad id":     []any{task("a1", "subagent", "running"), task("a b", "subagent", "running")},
		"no id":      []any{map[string]any{"type": "subagent", "status": "running"}},
		"numeric id": []any{map[string]any{"id": 7, "type": "subagent"}},
		"not tasks":  []any{"a1"},
	} {
		if got := built(t, stop(tasks)); got.Listed || len(got.Agents) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A task that may run agents of its own, which are not named, makes the list
	// incomplete until it is over. It still counts as a task.
	for _, kind := range []string{"workflow", "teammate", "something new", ""} {
		tasks := []any{task("a1", "subagent", "running"), task("t1", kind, "running")}
		if got := built(t, stop(tasks)); got.Listed || len(got.Agents) != 0 || got.Tasks != 2 {
			t.Errorf("%q: %+v", kind, got)
		}
		tasks[1] = task("t1", kind, "completed")
		if got := built(t, stop(tasks)); !got.Listed || !slices.Equal(got.Agents, []string{"a1"}) {
			t.Errorf("%q, over: %+v", kind, got)
		}
	}
	for _, kind := range []string{"shell", "monitor", "cloud session", "MCP task"} {
		if got := built(t, stop([]any{task("t1", kind, "running")})); !got.Listed || got.Tasks != 1 {
			t.Errorf("%q: %+v", kind, got)
		}
	}
	// Only a status that is plainly over leaves an agent out: the server ends
	// those, and drops their questions.
	entries := []any{
		task("w1", "subagent", "waiting_permission"), task("w2", "subagent", ""), task("s1", "shell", "waiting"),
	}
	for i, over := range []string{"completed", "failed", "killed", "stopped", "cancelled"} {
		entries = append(entries, task(fmt.Sprintf("o%d", i), "subagent", over))
	}
	if got := built(t, stop(entries)); !got.Listed || !slices.Equal(got.Agents, []string{"w1", "w2"}) || got.Tasks != 2 {
		t.Errorf("unknown status: %+v", got)
	}
	// Missing altogether, as from Codex, and on other events.
	if got := built(t, map[string]any{"hook_event_name": "Stop"}); got.Listed {
		t.Error("listed without tasks")
	}
	fields := stop([]any{task("a1", "subagent", "running")})
	fields["hook_event_name"] = "SubagentStop"
	if got := built(t, fields); got.Listed || got.Agents != nil || got.Tasks != 1 {
		t.Errorf("SubagentStop: %+v", got)
	}
}

func TestSpawnedAgent(t *testing.T) {
	call := func(tool string, response any) map[string]any {
		return map[string]any{"tool_name": tool, "tool_response": response}
	}
	for name, c := range map[string]struct {
		response   map[string]any
		background bool
	}{
		"foreground":        {map[string]any{"status": "completed", "agentId": "a1"}, false},
		"not async":         {map[string]any{"status": "completed", "isAsync": false, "agentId": "a1"}, false},
		"background":        {map[string]any{"status": "async_launched", "isAsync": true, "agentId": "a1"}, true},
		"completed, async":  {map[string]any{"status": "completed", "isAsync": true, "agentId": "a1"}, true},
		"odd isAsync":       {map[string]any{"status": "completed", "isAsync": "yes", "agentId": "a1"}, true},
		"no status":         {map[string]any{"agentId": "a1"}, true},
		"status of another": {map[string]any{"status": 1, "agentId": "a1"}, true},
	} {
		for _, tool := range []string{"Agent", "Task"} {
			got := built(t, call(tool, c.response))
			if got.SpawnedAgent != "a1" || got.Background != c.background {
				t.Errorf("%s, %s: %+v", tool, name, got)
			}
		}
	}
	done := map[string]any{"status": "completed", "agentId": "a1"}
	failed := call("Agent", done)
	failed["hook_event_name"] = "PostToolUseFailure"
	for name, fields := range map[string]map[string]any{
		"another tool": call("Bash", done),
		"a failure":    failed,
		"no id":        call("Agent", map[string]any{"status": "async_launched"}),
		"bad id":       call("Agent", map[string]any{"status": "completed", "agentId": "a b"}),
		"text":         call("Agent", "done"),
	} {
		if got := built(t, fields); got.SpawnedAgent != "" || got.Background {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
