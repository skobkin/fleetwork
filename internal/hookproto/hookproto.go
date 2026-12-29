// Package hookproto holds the types and names that fleetwork-client and the
// server share. It uses only the standard library.
package hookproto

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Version is the protocol version carried in Event.V.
const Version = 1

// Harness names.
const (
	HarnessClaude = "claude"
	HarnessCodex  = "codex"
)

// Hook event names, as sent by the harnesses in hook_event_name.
const (
	EventSessionStart     = "SessionStart"
	EventUserPromptSubmit = "UserPromptSubmit"
	// Claude Code only: a slash command, sent along with its prompt.
	EventUserPromptExpansion = "UserPromptExpansion"
	EventPreToolUse          = "PreToolUse"
	EventPostToolUse         = "PostToolUse"
	EventPostToolUseFailure  = "PostToolUseFailure"
	EventPermissionRequest   = "PermissionRequest"
	EventPermissionDenied    = "PermissionDenied"
	EventNotification        = "Notification"
	EventSubagentStart       = "SubagentStart"
	EventSubagentStop        = "SubagentStop"
	EventStop                = "Stop"
	EventStopFailure         = "StopFailure"
	EventInterrupt           = "Interrupt"
	EventSessionEnd          = "SessionEnd"
)

// Tool names the server and client treat specially.
const (
	ToolAskUserQuestion = "AskUserQuestion"
	// A sub-agent ends by handing its report back with this.
	ToolSubagentHandback = "SubagentHandback"
	ToolPlanSet          = "mcp__fleetwork__plan_set"
	ToolPlanUpdate       = "mcp__fleetwork__plan_update"
)

// Fields the client adds to the input of the two plan tools.
const (
	StampSession = "_fw_session"
	StampAgent   = "_fw_agent"
	StampHarness = "_fw_harness"
)

const (
	maxEventName     = 64
	maxCWD           = 4096
	maxClientVersion = 64
	// Client times outside these years are a broken clock.
	minYear, maxYear = 2020, 2099
	// MaxBackgroundAgents bounds the list of agents a stop names.
	MaxBackgroundAgents = 64
)

// Event is what the client posts for one hook call. It deliberately has no
// field for prompts, tool input or output, or messages.
type Event struct {
	V              int       `json:"v"`
	ClientVersion  string    `json:"client_version"`
	Harness        string    `json:"harness"`
	Event          string    `json:"event"`
	At             time.Time `json:"at"` // client start time, only compares events of one session
	SessionID      string    `json:"session_id"`
	AgentID        string    `json:"agent_id,omitempty"`
	AgentType      string    `json:"agent_type,omitempty"`
	CWD            string    `json:"cwd"`
	Project        string    `json:"project"`
	Branch         string    `json:"branch,omitempty"`
	Model          string    `json:"model,omitempty"`
	PermissionMode string    `json:"permission_mode,omitempty"`
	Source         string    `json:"source,omitempty"` // SessionStart
	Tool           string    `json:"tool,omitempty"`   // name only
	// ToolUseID tells parallel tool calls apart.
	ToolUseID       string `json:"tool_use_id,omitempty"`
	Notification    string `json:"notification,omitempty"` // type only
	StopHookActive  bool   `json:"stop_hook_active,omitempty"`
	BackgroundTasks int    `json:"background_tasks,omitempty"`
	// PromptID ties a command's expansion to its prompt.
	PromptID string `json:"prompt_id,omitempty"`
	Command  string `json:"command,omitempty"` // UserPromptExpansion, name only
	// Report marks a prompt that is a background agent's report.
	Report bool `json:"report,omitempty"`
	// BackgroundAgents are the running sub-agents a stop lists; it is complete
	// only with AgentsListed.
	BackgroundAgents []string `json:"background_agents,omitempty"`
	AgentsListed     bool     `json:"agents_listed,omitempty"`
	// SpawnedAgent is the agent an Agent or Task call started. Without
	// SpawnedBackground the call also saw it finish.
	SpawnedAgent      string `json:"spawned_agent,omitempty"`
	SpawnedBackground bool   `json:"spawned_background,omitempty"`
}

// Reply is the server's answer to an Event.
type Reply struct {
	Context string `json:"context,omitempty"` // becomes additionalContext
	Block   string `json:"block,omitempty"`   // becomes a stop block with this reason
	// ServerVersion is what an older client updates itself to.
	ServerVersion string `json:"server_version"`
}

var (
	idPattern      = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	commandPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
)

// ValidID reports whether v can be the ID of an agent, prompt or tool call.
func ValidID(v string) bool { return idPattern.MatchString(v) }

// ValidCommand reports whether v can be the name of a command.
func ValidCommand(v string) bool { return commandPattern.MatchString(v) }

// Invisible reports whether r is a format character (Unicode category Cf), such
// as a bidirectional control, which changes how text reads or hides in it. The
// zero width joiner and non-joiner are not counted: emoji and some languages
// need them.
func Invisible(r rune) bool {
	return r != '\u200c' && r != '\u200d' && unicode.Is(unicode.Cf, r)
}

// unsafeInPath reports whether r must not be part of a path that may end up in
// a command to paste.
func unsafeInPath(r rune) bool { return unicode.IsControl(r) || Invisible(r) }

// Validate checks the fields the server relies on. Other free text is cut to
// length where it is stored, so that a long branch name doesn't lose events.
func (e Event) Validate() error {
	switch {
	case e.V != Version:
		return errors.New("unsupported protocol version")
	case len(e.ClientVersion) > maxClientVersion ||
		strings.ContainsFunc(e.ClientVersion, func(r rune) bool { return r < ' ' || r > '~' }):
		return errors.New("client_version must be at most 64 printable ASCII characters")
	case e.At.UTC().Year() < minYear || e.At.UTC().Year() > maxYear:
		return errors.New("at is missing or not between 2020 and 2100")
	case e.Harness != HarnessClaude && e.Harness != HarnessCodex:
		return errors.New("unknown harness")
	case e.Event == "" || len(e.Event) > maxEventName:
		return errors.New("missing or oversized event name")
	case !idPattern.MatchString(e.SessionID):
		return errors.New("invalid session_id")
	case e.AgentID != "" && !idPattern.MatchString(e.AgentID):
		return errors.New("invalid agent_id")
	case e.ToolUseID != "" && !idPattern.MatchString(e.ToolUseID):
		return errors.New("invalid tool_use_id")
	case len(e.CWD) > maxCWD || !path.IsAbs(e.CWD) || strings.ContainsFunc(e.CWD, unsafeInPath):
		return errors.New("cwd must be an absolute path without control or invisible characters")
	case e.PromptID != "" && !ValidID(e.PromptID):
		return errors.New("invalid prompt_id")
	case e.Command != "" && !ValidCommand(e.Command):
		return errors.New("invalid command")
	case len(e.BackgroundAgents) > MaxBackgroundAgents ||
		slices.ContainsFunc(e.BackgroundAgents, func(id string) bool { return !ValidID(id) }):
		return errors.New("invalid background_agents")
	case e.SpawnedAgent != "" && !ValidID(e.SpawnedAgent):
		return errors.New("invalid spawned_agent")
	case e.BackgroundTasks < 0:
		return errors.New("negative background_tasks")
	}

	return nil
}
