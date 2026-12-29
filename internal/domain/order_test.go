package domain

import (
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

// overtaken returns a rig in which a sub-agent's event has just arrived, and
// the option that dates the next event 10 ms before it.
func overtaken(t *testing.T) (*rig, opt) {
	t.Helper()
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"), use("s1"))

	return r, sentAt(r.client().Add(-10 * time.Millisecond))
}

// Hooks of different agents are separate processes, so their arrival order says
// nothing: one agent's event never makes another's late.
func TestOrderingIsPerAgent(t *testing.T) {
	r, before := overtaken(t)
	r.apply(hookproto.EventPermissionRequest, tool("Bash"), before)
	r.want(StateWaiting)

	r, before = overtaken(t)
	r.apply(hookproto.EventSessionEnd, before)
	r.want(StateEnded)

	r, before = overtaken(t)
	r.apply(hookproto.EventStop, before)
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateIdle)

	r, before = overtaken(t)
	r.s.BlockedThisTurn = true
	r.apply(hookproto.EventUserPromptSubmit, before)
	if r.s.BlockedThisTurn {
		t.Error("the new turn was discarded")
	}

	// Two sub-agents stop and the older stop arrives second.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventSubagentStart, agent("a2"))
	r.apply(hookproto.EventStop)
	older := sentAt(r.client().Add(500 * time.Millisecond))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a2"), older)
	r.want(StateIdle)
}

// What a sub-agent sent before the end of the session does not reopen it, and
// what it sent before an interrupt does not revive it.
func TestLateSubagentEvents(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	before := sentAt(r.client().Add(10 * time.Millisecond))
	r.apply(hookproto.EventSessionEnd)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"), before)
	r.apply(hookproto.EventPostToolUse, agent("a2"), tool("Read"), before)
	r.want(StateEnded)
	if r.s.running() {
		t.Errorf("running: %+v", r.s.Subagents)
	}

	r = in(t, StateWorking)
	r.pre("Agent", "call")
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	before = sentAt(r.client().Add(10 * time.Millisecond))
	r.apply(hookproto.EventInterrupt)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"), before)
	r.want(StateIdle)
	if r.s.running() {
		t.Errorf("running: %+v", r.s.Subagents)
	}
}

func TestStaleSubagentStopSettles(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop)
	stopSent := r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"))
	r.apply(hookproto.EventSubagentStop, agent("a1"), sentAt(stopSent))
	r.want(StateIdle)

	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	stopSent = r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventPermissionRequest, agent("a1"), tool("Bash"))
	r.apply(hookproto.EventSubagentStop, agent("a1"), sentAt(stopSent))
	r.want(StateWorking)
}

// Tool reports are sent in the background, so one sent after the SessionEnd may
// arrive first. The end still counts.
func TestLateSessionEnd(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"))
	r.apply(hookproto.EventPermissionRequest, tool("Bash"))
	r.apply(hookproto.EventPostToolUse, tool("Read"), use("t2"))
	end := r.client().Add(-10 * time.Millisecond)
	r.apply(hookproto.EventSessionEnd, sentAt(end))
	r.want(StateEnded)
	r.wantTools()
	if len(r.s.Waits) != 0 || r.s.running() || r.s.EndedAt == nil {
		t.Errorf("left after the end: waits %+v, sub-agents %+v", r.s.Waits, r.s.Subagents)
	}
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"), sentAt(end.Add(5*time.Millisecond)))
	r.want(StateEnded)
}

// A late SessionEnd loses only to a newer prompt or session start: those show
// that the session is in use again.
func TestLateSessionEndAfterNewerEvents(t *testing.T) {
	rows := []struct {
		name  string
		event string
		opts  []opt
		want  State
	}{
		{"prompt", hookproto.EventUserPromptSubmit, nil, StateWorking},
		{"resume", hookproto.EventSessionStart, []opt{source("resume")}, StateIdle},
		// Compaction happens inside a running session.
		{"compact", hookproto.EventSessionStart, []opt{source("compact")}, StateEnded},
		{"stop", hookproto.EventStop, nil, StateEnded},
	}
	for _, row := range rows {
		state := StateWorking
		if row.name == "resume" {
			state = StateIdle
		}
		r := in(t, state)
		before := sentAt(r.client().Add(500 * time.Millisecond))
		r.apply(row.event, row.opts...)
		r.apply(hookproto.EventSessionEnd, before)
		if r.s.State != row.want {
			t.Errorf("%s: %s, want %s", row.name, r.s.State, row.want)
		}
	}
}

// A late end closes the session, but what it says about it is out of date, and
// events between it and the newest one stay late.
func TestLateSessionEndKeepsNewerFacts(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"))
	newest := r.s.MainClientAt
	r.apply(hookproto.EventSessionEnd, sentAt(newest.Add(-10*time.Millisecond)), func(e *hookproto.Event) {
		e.Branch, e.Model = "old", "m0"
	})
	r.want(StateEnded)
	if r.s.Branch != "main" || r.s.Model != "m1" || !r.s.MainClientAt.Equal(newest) {
		t.Errorf("branch %q, model %q, client time %v, want %v", r.s.Branch, r.s.Model, r.s.MainClientAt, newest)
	}
	r.apply(hookproto.EventPostToolUse, tool("Read"), use("unseen"), sentAt(newest.Add(-5*time.Millisecond)))
	r.want(StateEnded)
}
