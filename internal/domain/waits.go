package domain

import (
	"slices"
	"time"

	"fleetwork/internal/hookproto"
)

// Wait is one question the user has not answered yet.
type Wait struct {
	AgentID   string    // empty for the main agent
	Tool      string    // empty when the harness did not say
	ToolUseID string    // unknown for permission requests
	At        time.Time // client time it was asked
}

// asks reports whether an event puts a question to the user.
func asks(e hookproto.Event) bool {
	switch e.Event {
	case hookproto.EventPermissionRequest:
		return true
	case hookproto.EventPreToolUse:
		return e.Tool == hookproto.ToolAskUserQuestion
	case hookproto.EventNotification:
		return e.Notification == "permission_prompt" || e.Notification == "elicitation_dialog" ||
			e.Notification == "agent_needs_input"
	}

	return false
}

// addWait records a question and reports whether the session has a new or
// repeated one to wait for.
func (s *Session) addWait(e hookproto.Event) bool {
	w := Wait{AgentID: e.AgentID, Tool: clip(e.Tool), ToolUseID: e.ToolUseID, At: e.At}
	if e.Event == hookproto.EventNotification {
		// It follows the request it is about, which says more.
		if len(s.Waits) > 0 {
			return false
		}
		w.Tool = ""
	}
	for i, old := range s.Waits {
		if w.Tool == "" || old.AgentID != w.AgentID || old.Tool != w.Tool {
			continue
		}
		// AskUserQuestion is reported twice: by its start, with an ID, and by
		// a permission request without one.
		if old.ToolUseID == "" && w.ToolUseID != "" {
			s.Waits[i].ToolUseID = w.ToolUseID

			return true
		}
		if old.ToolUseID != "" && (w.ToolUseID == "" || w.ToolUseID == old.ToolUseID) {
			return true
		}
	}
	s.Waits = append(s.Waits, w)
	s.Waits = s.Waits[max(0, len(s.Waits)-MaxWaits):]

	return true
}

// answer drops the question whose tool finished or was denied. Without an ID
// on both sides it is matched by agent and tool name, and then only by an
// event that is not older than the question.
func (s *Session) answer(e hookproto.Event) {
	i := slices.IndexFunc(s.Waits, func(w Wait) bool {
		return w.AgentID == e.AgentID && e.ToolUseID != "" && w.ToolUseID == e.ToolUseID
	})
	if i < 0 {
		i = slices.IndexFunc(s.Waits, func(w Wait) bool {
			return w.AgentID == e.AgentID && w.Tool != "" && w.Tool == e.Tool &&
				(w.ToolUseID == "" || e.ToolUseID == "") && (e.At.IsZero() || !e.At.Before(w.At))
		})
	}
	if i >= 0 {
		s.Waits = slices.Delete(s.Waits, i, i+1)
	}
}

// clearWaits drops the questions of one agent; "" is the main agent.
func (s *Session) clearWaits(agentID string) {
	s.Waits = slices.DeleteFunc(s.Waits, func(w Wait) bool { return w.AgentID == agentID })
}

// asking reports whether an agent has an open question.
func (s *Session) asking(agentID string) bool {
	return slices.ContainsFunc(s.Waits, func(w Wait) bool { return w.AgentID == agentID })
}

// answerUnnamed drops the questions that name no tool: any tool event of the
// main agent shows it went on.
func (s *Session) answerUnnamed() {
	s.Waits = slices.DeleteFunc(s.Waits, func(w Wait) bool { return w.Tool == "" })
}

// resolve makes the session wait exactly while there are open questions.
func (t *transition) resolve() {
	s := t.s
	switch {
	case s.State == StateEnded:
		s.Waits = nil
	case len(s.Waits) > 0:
		s.State = StateWaiting
	case s.State == StateWaiting:
		s.State = StateWorking
		t.settle()
	}
}
