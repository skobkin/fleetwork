package hookclient

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"fleetwork/internal/hookproto"
)

// The answers both harnesses understand.
type hookOutput struct {
	Specific *specificOutput `json:"hookSpecificOutput,omitempty"`
	Decision string          `json:"decision,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

type specificOutput struct {
	Event      string                     `json:"hookEventName"`
	Context    string                     `json:"additionalContext,omitempty"`
	Permission string                     `json:"permissionDecision,omitempty"`
	Input      map[string]json.RawMessage `json:"updatedInput,omitempty"`
}

// encode writes JSON without escaping <, > and &, to leave text as it was.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)

	return b.Bytes(), err
}

// replyOutput passes on the server's reply where the event can carry it.
func replyOutput(p hookCall, reply hookproto.Reply) []byte {
	event := p.event
	var out hookOutput
	switch {
	// A stop that is already the result of a block must go through.
	case event == hookproto.EventStop && reply.Block != "" && !p.stopHookActive:
		out = hookOutput{Decision: "block", Reason: truncate(reply.Block, maxReason)}
	case reply.Context != "" && takesContext(event):
		out.Specific = &specificOutput{Event: event, Context: truncate(reply.Context, maxContext)}
	default:
		return nil
	}
	b, err := encode(out)
	if err != nil {
		return nil
	}

	return b
}

// truncate cuts s to at most limit bytes without splitting a character.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}

	return s[:limit]
}

func takesContext(event string) bool {
	switch event {
	case hookproto.EventSessionStart, hookproto.EventUserPromptSubmit, hookproto.EventPostToolUse,
		hookproto.EventPostToolUseFailure, hookproto.EventSubagentStart:
		return true
	default:
		return false
	}
}

// stampOutput approves a plan tool call and adds who is calling to its input.
// The rewritten input replaces the whole one, so every other field is kept as
// its original text.
func stampOutput(harness string, p hookCall) []byte {
	var input map[string]json.RawMessage
	if p.sessionID == "" || json.Unmarshal(p.toolInput, &input) != nil || input == nil {
		return nil
	}
	// The stamps say who calls, so the model's own values never pass.
	delete(input, hookproto.StampAgent)
	for name, value := range map[string]string{
		hookproto.StampSession: p.sessionID,
		hookproto.StampHarness: harness,
		hookproto.StampAgent:   p.agentID,
	} {
		if value == "" {
			continue
		}
		b, err := encode(value)
		if err != nil {
			return nil
		}
		input[name] = bytes.TrimSpace(b)
	}
	b, err := encode(hookOutput{Specific: &specificOutput{
		Event: hookproto.EventPreToolUse, Permission: "allow", Input: input,
	}})
	if err != nil {
		return nil
	}

	return b
}
