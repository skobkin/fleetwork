package hookclient

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"

	"fleetwork/internal/hookproto"
)

// maxField bounds the descriptive strings that are sent.
const maxField = 200

var toolUseIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// hookCall is what the client reads from a hook call. Everything it does not
// name here stays on the machine.
type hookCall struct {
	event, sessionID, agentID, agentType, cwd, model, permissionMode string
	source, tool, toolUseID, notification                            string
	rawTool                                                          string // decides approval
	mcpSource                                                        string // where Claude Code got the tool's server from
	stopHookActive                                                   bool
	backgroundTasks                                                  int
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
	var server struct {
		Source string `json:"source"`
	}
	if json.Unmarshal(fields["mcp_server"], &server) == nil {
		p.mcpSource = server.Source
	}

	return p, true
}

// running counts the background tasks that are still running. Nothing else
// about them is kept.
func running(raw json.RawMessage) int {
	var tasks []struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &tasks) != nil {
		return 0
	}
	n := 0
	for _, t := range tasks {
		if t.Status == "" || t.Status == "running" {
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
	id := p.toolUseID
	// The server refuses the whole event for a bad ID; it can do without one.
	if !toolUseIDPattern.MatchString(id) {
		id = ""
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
	}
}
