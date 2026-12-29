package domain

import (
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

// Claude reports nothing when the user declines: the agent just goes on.
func TestSilentDenial(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "b1")
	r.ask("Bash")
	r.wait(2 * time.Second) // the event itself adds the third second
	r.pre("Read", "r1")
	r.want(StateWorking)
	r.wantTools("r1")
	if len(r.s.Waits) != 0 {
		t.Errorf("waits: %+v", r.s.Waits)
	}
	// A later call of the same tool is not mistaken for the denied one.
	r.pre("Bash", "b2")
	r.ask("Bash")
	r.post("Bash", "b2")
	r.want(StateWorking)

	// A start within the margin is a parallel call.
	r = in(t, StateWorking)
	r.pre("Bash", "b1")
	r.ask("Bash")
	r.wait(time.Second)
	r.pre("Read", "r1")
	r.want(StateWaiting)
	r.wantTools("b1", "r1")

	// Only the same agent's questions.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.pre("Bash", "s1", agent("a1"))
	r.ask("Bash", agent("a1"))
	r.wait(5 * time.Second)
	r.pre("Read", "r1")
	r.want(StateWaiting)
	r.pre("Grep", "s2", agent("a1"))
	r.want(StateWorking)
	r.wantTools("r1", "s2")

	// Even when the next call finished before its start arrived.
	r = in(t, StateWorking)
	r.ask("Bash")
	r.wait(5 * time.Second)
	sent := r.client()
	r.post("Read", "r1")
	r.pre("Read", "r1", sentAt(sent))
	r.want(StateWorking)
}

// foreground starts a sub-agent the way Claude runs one the main agent waits for.
func foreground(t *testing.T, call string) *rig {
	t.Helper()
	r := in(t, StateWorking)
	r.pre(call, "call")
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.pre("Bash", "s1", agent("a1"))
	r.ask("Bash", agent("a1"))

	return r
}

func TestInterruptEndsForegroundSubagents(t *testing.T) {
	for event, want := range map[string]State{
		hookproto.EventInterrupt:        StateIdle,
		hookproto.EventStopFailure:      StateIdle,
		hookproto.EventUserPromptSubmit: StateWorking,
	} {
		for _, call := range []string{"Agent", "Task"} {
			r := foreground(t, call)
			r.apply(event)
			if r.s.State != want || r.s.running() || len(r.s.Waits) != 0 || len(r.s.Tools) != 0 {
				t.Errorf("%s during %s: %s %+v %+v", event, call, r.s.State, r.s.Waits, r.s.Tools)
			}
		}
	}

	// The start of the call may arrive a little after the sub-agent's.
	r := in(t, StateWorking)
	sent := r.client()
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.pre("Agent", "call", sentAt(sent))
	r.apply(hookproto.EventInterrupt)
	r.want(StateIdle)

	// A background sub-agent goes on: its spawning call is over, or it started
	// before the call that is in flight.
	for name, setup := range map[string]func(r *rig){
		"finished call": func(r *rig) {
			r.pre("Agent", "bg")
			r.apply(hookproto.EventSubagentStart, agent("a1"))
			r.post("Agent", "bg")
		},
		"older than the call": func(r *rig) {
			r.apply(hookproto.EventSubagentStart, agent("a1"))
			r.wait(10 * time.Second)
			r.pre("Agent", "fg")
		},
	} {
		for _, event := range []string{hookproto.EventInterrupt, hookproto.EventUserPromptSubmit} {
			r := in(t, StateWorking)
			setup(r)
			r.apply(event)
			if !r.s.running() || r.s.State != StateWorking {
				t.Errorf("%s, %s: %s %+v", name, event, r.s.State, r.s.Subagents)
			}
			r.apply(hookproto.EventSubagentStop, agent("a1"))
			if event == hookproto.EventInterrupt {
				r.want(StateIdle)
			}
		}
	}
}

// A call cut off by the end of its turn may still report its own end, from a
// hook that starts after the one that ended the turn. That is no new work.
func TestCutOffCallDoesNotResumeWork(t *testing.T) {
	for _, finish := range []string{
		hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure, hookproto.EventPermissionDenied,
	} {
		for _, end := range []string{hookproto.EventInterrupt, hookproto.EventStopFailure, hookproto.EventStop} {
			r := in(t, StateWorking)
			r.pre("Bash", "cut")
			r.apply(end)
			r.apply(finish, tool("Bash"), use("cut"))
			if r.s.State != StateIdle || !r.s.TurnEnded {
				t.Errorf("%s after %s: %s", finish, end, r.s.State)
			}
			// A call of a later turn is work again.
			r.pre("Bash", "next")
			r.want(StateWorking)
		}

		r := foreground(t, "Agent")
		r.apply(hookproto.EventInterrupt)
		r.apply(finish, agent("a1"), tool("Bash"), use("s1"))
		r.apply(finish, tool("Agent"), use("call"))
		if r.s.State != StateIdle || r.s.running() {
			t.Errorf("%s of an interrupted sub-agent: %s %+v", finish, r.s.State, r.s.Subagents)
		}
	}

	// A new prompt closes the calls too, but its turn goes on.
	r := in(t, StateWorking)
	r.pre("Bash", "cut")
	r.apply(hookproto.EventUserPromptSubmit)
	r.apply(hookproto.EventPostToolUseFailure, tool("Bash"), use("cut"))
	r.want(StateWorking)
}

func TestParallelCallOfTheSameTool(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "quick")
	r.pre("Bash", "asked")
	r.ask("Bash")
	r.post("Bash", "quick")
	r.want(StateWaiting)
	r.post("Bash", "asked")
	r.want(StateWorking)
}

func TestLaterStopAdvancesTheEndOfASubagent(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Agent", "call")
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventInterrupt)
	sent := r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	// Sent between the two, so it must not revive the sub-agent.
	r.pre("Bash", "s1", agent("a1"), sentAt(sent))
	r.wantTools()
	if r.s.running() {
		t.Errorf("revived: %+v", r.s.Subagents)
	}
}

func TestRequestReplacesEarlierNotification(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "b1")
	sent := r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventNotification, notification("permission_prompt"))
	r.ask("Bash", sentAt(sent))
	if len(r.s.Waits) != 1 || r.s.Waits[0].Tool != "Bash" {
		t.Fatalf("waits: %+v", r.s.Waits)
	}
	r.post("Bash", "b1")
	r.want(StateWorking)

	// Another kind of dialog stays.
	r = in(t, StateWorking)
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"))
	r.ask("Bash", agent("a1"))
	if len(r.s.Waits) != 2 {
		t.Errorf("waits: %+v", r.s.Waits)
	}
}

// Claude reports no finish for a call a deny rule blocks, so it stays in
// flight; it must not keep a later question of the same tool open.
func TestBlockedCallDoesNotHoldALaterQuestion(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "blocked")
	r.wait(10 * time.Second)
	r.pre("Bash", "asked")
	r.ask("Bash")
	r.post("Bash", "asked")
	r.want(StateWorking)
}
