package domain

import (
	"slices"
	"strings"
	"time"

	"fleetwork/internal/hookproto"
)

// Wait is one question the user has not answered yet.
type Wait struct {
	AgentID   string    // empty for the main agent
	Tool      string    // empty when the harness did not say
	ToolUseID string    // unknown for permission requests
	At        time.Time // client time it was asked
	Prompt    bool      // only a permission_prompt notification told of it
}

// asks reports whether an event puts a question to the user.
func asks(e hookproto.Event) bool {
	switch e.Event {
	case hookproto.EventPermissionRequest:
		return true
	case hookproto.EventPreToolUse:
		return e.Tool == hookproto.ToolAskUserQuestion
	case hookproto.EventNotification:
		switch e.Notification {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			return true
		}
	}

	return false
}

// addWait records a question and reports whether the session has a new or
// repeated one to wait for.
func (s *Session) addWait(e hookproto.Event) bool {
	w := Wait{AgentID: e.AgentID, Tool: clip(e.Tool), ToolUseID: e.ToolUseID, At: e.At}
	if e.Event == hookproto.EventNotification {
		if s.toldOf(e) {
			return false
		}
		w.Tool, w.Prompt = "", e.Notification == "permission_prompt"
	}
	if w.Tool != "" {
		// The notification may have overtaken the request it is about.
		s.Waits = slices.DeleteFunc(s.Waits, func(old Wait) bool { return old.Prompt })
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

// toldOf reports whether a notification adds nothing to the open questions. It
// follows the request it is about, which says more. An MCP server's dialog has
// no request, so it is only known if its agent has one open already, or if the
// call it may come from is still listed as a question.
func (s *Session) toldOf(e hookproto.Event) bool {
	if e.Notification != "elicitation_dialog" && e.Notification != "elicitation_url_dialog" {
		return len(s.Waits) > 0
	}

	return slices.ContainsFunc(s.Waits, func(w Wait) bool {
		return w.Tool == "" && !w.Prompt && w.AgentID == e.AgentID || strings.HasPrefix(w.Tool, "mcp__")
	})
}

// answer drops the question whose tool finished or was denied. Without an ID
// on both sides it is matched by agent and tool name, and then only by an
// event that is not older than the question, and only if the agent has fewer
// calls of that tool still running than open questions about it: otherwise the
// finished call was another one.
func (s *Session) answer(e hookproto.Event) {
	i := slices.IndexFunc(s.Waits, func(w Wait) bool {
		return w.AgentID == e.AgentID && e.ToolUseID != "" && w.ToolUseID == e.ToolUseID
	})
	if i < 0 {
		i = slices.IndexFunc(s.Waits, func(w Wait) bool {
			return w.AgentID == e.AgentID && w.Tool != "" && w.Tool == e.Tool &&
				(w.ToolUseID == "" || e.ToolUseID == "") && (e.At.IsZero() || !e.At.Before(w.At))
		})
		if i >= 0 && s.runningCalls(s.Waits[i]) >= s.openQuestions(e.AgentID, e.Tool) {
			return
		}
	}
	if i >= 0 {
		s.Waits = slices.Delete(s.Waits, i, i+1)
	}
}

// runningCalls counts the running calls a question could be about. One that
// started well before it was blocked without a word, or has no part in it.
func (s *Session) runningCalls(w Wait) int {
	n := 0
	for _, t := range s.Tools {
		if t.AgentID == w.AgentID && t.Name == w.Tool && w.At.Sub(t.ClientAt) < declinedAfter {
			n++
		}
	}

	return n
}

func (s *Session) openQuestions(agentID, tool string) int {
	n := 0
	for _, w := range s.Waits {
		if w.AgentID == agentID && w.Tool == tool {
			n++
		}
	}

	return n
}

// moveOn closes the questions an agent has left behind by starting a tool well
// after them: a declined call is reported by nothing else. The margin keeps
// calls started in parallel from hiding a question. The declined call is no
// longer running either.
func (s *Session) moveOn(e hookproto.Event) {
	var declined []Wait
	s.Waits = slices.DeleteFunc(s.Waits, func(w Wait) bool {
		left := w.AgentID == e.AgentID && !w.At.IsZero() && e.At.Sub(w.At) >= declinedAfter
		if left {
			declined = append(declined, w)
		}

		return left
	})
	for _, w := range declined {
		id := w.ToolUseID
		if id == "" {
			id = s.askedCall(w)
		}
		s.finishTool(id)
	}
}

// askedCall finds the running call a question without an ID was about: the
// latest of that tool started before it.
func (s *Session) askedCall(w Wait) string {
	for _, t := range slices.Backward(s.Tools) {
		if t.AgentID == w.AgentID && t.Name == w.Tool && !t.ClientAt.After(w.At) {
			return t.ID
		}
	}

	return ""
}

// clearWaits drops the questions of one agent; "" is the main agent.
func (s *Session) clearWaits(agentID string) {
	s.Waits = slices.DeleteFunc(s.Waits, func(w Wait) bool { return w.AgentID == agentID })
}

// answerUnnamed drops the questions of one agent that name no tool: any tool
// event of that agent shows it went on. "" is the main agent.
func (s *Session) answerUnnamed(agentID string) {
	s.Waits = slices.DeleteFunc(s.Waits, func(w Wait) bool { return w.Tool == "" && w.AgentID == agentID })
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
