package hookclient

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"fleetwork/internal/hookproto"
)

// maxField bounds the descriptive strings that are sent.
const maxField = 200

// hookCall is what the client reads from a hook call. Everything it does not
// name here stays on the machine.
type hookCall struct {
	event, sessionID, agentID, agentType, cwd, model, permissionMode string
	source, tool, toolUseID, notification                            string
	rawTool                                                          string // decides approval
	mcpSource                                                        string // where Claude Code got the tool's server from
	stopHookActive                                                   bool
	backgroundTasks                                                  int
	promptID, command, spawnedAgent                                  string
	report, agentsListed, spawnedBackground                          bool
	backgroundAgents                                                 []string
	toolInput                                                        json.RawMessage // only goes back to the harness
}

// parse reads the fields one by one, so that one of an unexpected type does not
// cost the others.
func parse(raw []byte) (hookCall, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return hookCall{}, false
	}
	text := func(name string) string {
		var s string
		if json.Unmarshal(fields[name], &s) != nil {
			return ""
		}

		return s
	}
	p := hookCall{
		event:          text("hook_event_name"),
		sessionID:      text("session_id"),
		agentID:        text("agent_id"),
		agentType:      clip(text("agent_type")),
		cwd:            text("cwd"),
		model:          clip(text("model")),
		permissionMode: clip(text("permission_mode")),
		source:         clip(text("source")),
		tool:           clip(text("tool_name")),
		rawTool:        text("tool_name"),
		toolUseID:      text("tool_use_id"),
		notification:   clip(text("notification_type")),
		toolInput:      fields["tool_input"],
	}
	if json.Unmarshal(fields["stop_hook_active"], &p.stopHookActive) != nil {
		p.stopHookActive = false
	}
	p.backgroundTasks = running(fields["background_tasks"])
	p.promptID = text("prompt_id")
	switch p.event {
	case hookproto.EventUserPromptExpansion:
		p.command = text("command_name")
	case hookproto.EventUserPromptSubmit:
		p.report = isReport(text("prompt"))
	case hookproto.EventStop:
		p.backgroundAgents, p.agentsListed = runningAgents(fields["background_tasks"])
	case hookproto.EventPostToolUse:
		if p.rawTool == "Agent" || p.rawTool == "Task" {
			p.spawnedAgent, p.spawnedBackground = spawned(fields["tool_response"])
		}
	}
	var server struct {
		Source string `json:"source"`
	}
	if json.Unmarshal(fields["mcp_server"], &server) == nil {
		p.mcpSource = server.Source
	}

	return p, true
}

// isReport reports whether a prompt is a background agent's report. The prompt
// itself is not sent.
func isReport(prompt string) bool {
	prompt = strings.TrimLeftFunc(prompt, unicode.IsSpace)

	return strings.HasPrefix(prompt, "<task-notification>") || strings.HasPrefix(prompt, `<agent-message from="`)
}

// runningAgents lists the IDs of the sub-agents among the background tasks that
// are not over. It is all or nothing: the server ends the agents a list leaves
// out, so a task that may run agents of its own, which are not named, makes the
// list incomplete.
func runningAgents(raw json.RawMessage) ([]string, bool) {
	var tasks []task
	// A null would decode into an empty list.
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) || json.Unmarshal(raw, &tasks) != nil {
		return nil, false
	}
	var ids []string
	for _, t := range tasks {
		if t.over() {
			continue
		}
		if !t.agent() {
			if t.mayRunAgents() {
				return nil, false
			}

			continue
		}
		var id string
		if json.Unmarshal(t.ID, &id) != nil || !hookproto.ValidID(id) || len(ids) == hookproto.MaxBackgroundAgents {
			return nil, false
		}
		ids = append(ids, id)
	}

	return ids, true
}

// spawned reads which agent an Agent or Task call started, and whether it may
// still be running: only a plain "completed" says it is not. Nothing else of
// the response is kept.
func spawned(raw json.RawMessage) (id string, background bool) {
	var response map[string]json.RawMessage
	if json.Unmarshal(raw, &response) != nil || json.Unmarshal(response["agentId"], &id) != nil || !hookproto.ValidID(id) {
		return "", false
	}
	var status string
	var async bool
	done := json.Unmarshal(response["status"], &status) == nil && status == "completed"
	if v, ok := response["isAsync"]; ok && (json.Unmarshal(v, &async) != nil || async) {
		done = false
	}

	return id, !done
}

// task is what is read of a background task.
type task struct {
	ID     json.RawMessage `json:"id"`
	Type   json.RawMessage `json:"type"`
	Status string          `json:"status"`
}

// kind is the task's type, empty if it can't be read.
func (t task) kind() string {
	var kind string
	if json.Unmarshal(t.Type, &kind) != nil {
		return ""
	}

	return kind
}

func (t task) agent() bool { return t.kind() == "subagent" }

// mayRunAgents reports whether a task other than a sub-agent may have agents
// that send events: a workflow, a teammate or a type not known here.
func (t task) mayRunAgents() bool {
	switch t.kind() {
	case "shell", "monitor", "cloud session", "MCP task":
		return false
	default:
		return true
	}
}

// over reports whether a task's status plainly says that it ended.
func (t task) over() bool {
	switch t.Status {
	case "completed", "failed", "killed", "stopped", "cancelled":
		return true
	default:
		return false
	}
}

// running reports whether a task goes on. A sub-agent does unless its status
// is plainly over: it may be waiting for the user under another one.
func (t task) running() bool {
	return t.Status == "" || t.Status == "running" || t.agent() && !t.over()
}

// running counts the background tasks that go on, the agents among them as
// runningAgents lists them. Nothing else about them is kept.
func running(raw json.RawMessage) int {
	var tasks []task
	if json.Unmarshal(raw, &tasks) != nil {
		return 0
	}
	n := 0
	for _, t := range tasks {
		if t.running() {
			n++
		}
	}

	return n
}

// clip drops control characters and cuts overlong text.
func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, s)
	if len(s) > maxField {
		s = strings.ToValidUTF8(s[:maxField], "")
	}

	return s
}

func (p hookCall) build(harness, version string, at time.Time) hookproto.Event {
	// The server refuses the whole event for a bad ID or name; it can do
	// without one.
	id, promptID, command := p.toolUseID, p.promptID, p.command
	if !hookproto.ValidID(id) {
		id = ""
	}
	if !hookproto.ValidID(promptID) {
		promptID = ""
	}
	if !hookproto.ValidCommand(command) {
		command = ""
	}

	return hookproto.Event{
		V:               hookproto.Version,
		ClientVersion:   version,
		Harness:         harness,
		Event:           p.event,
		At:              at.UTC(),
		SessionID:       p.sessionID,
		AgentID:         p.agentID,
		AgentType:       p.agentType,
		CWD:             p.cwd,
		Model:           p.model,
		PermissionMode:  p.permissionMode,
		Source:          p.source,
		Tool:            p.tool,
		ToolUseID:       id,
		Notification:    p.notification,
		StopHookActive:  p.stopHookActive,
		BackgroundTasks: p.backgroundTasks,

		PromptID:          promptID,
		Command:           command,
		Report:            p.report,
		BackgroundAgents:  p.backgroundAgents,
		AgentsListed:      p.agentsListed,
		SpawnedAgent:      p.spawnedAgent,
		SpawnedBackground: p.spawnedBackground,
	}
}
