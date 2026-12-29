package domain

import (
	"strconv"
	"strings"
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

// closedBy starts a call and ends its turn.
func closedBy(event string) func(r *rig) {
	return func(r *rig) {
		r.pre("Bash", "cut")
		r.apply(event)
	}
}

// A call still open when its session ended reports its own end while the session
// closes. That is no new work, so the session stays ended.
func TestCallEndedAfterSessionEndDoesNotReopen(t *testing.T) {
	for _, finish := range []string{
		hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure, hookproto.EventPermissionDenied,
	} {
		for name, c := range map[string]struct {
			setup func(r *rig)
			late  []opt
		}{
			"main agent": {
				func(r *rig) { r.pre("Bash", "cut") },
				[]opt{tool("Bash"), use("cut")},
			},
			"foreground sub-agent": {
				func(r *rig) {
					r.pre("Agent", "call")
					r.apply(hookproto.EventSubagentStart, agent("a1"))
					r.pre("Bash", "cut", agent("a1"))
				},
				[]opt{agent("a1"), tool("Bash"), use("cut")},
			},
			"background sub-agent": {
				func(r *rig) {
					r.apply(hookproto.EventSubagentStart, agent("a1"))
					r.pre("Bash", "cut", agent("a1"))
					r.apply(hookproto.EventStop)
				},
				[]opt{agent("a1"), tool("Bash"), use("cut")},
			},
			"interrupted before the end": {closedBy(hookproto.EventInterrupt), []opt{tool("Bash"), use("cut")}},
			"failed before the end":      {closedBy(hookproto.EventStopFailure), []opt{tool("Bash"), use("cut")}},
			"stopped before the end":     {closedBy(hookproto.EventStop), []opt{tool("Bash"), use("cut")}},
		} {
			r := in(t, StateWorking)
			c.setup(r)
			r.apply(hookproto.EventSessionEnd)
			calls := r.s.ToolCalls
			r.apply(finish, c.late...)
			if r.s.State != StateEnded || r.s.EndedAt == nil || r.s.running() {
				t.Errorf("%s, %s: %s %+v", name, finish, r.s.State, r.s.Subagents)
			}
			// It is still counted, like any finished call of the main agent.
			counted := 0
			if finish != hookproto.EventPermissionDenied && !strings.HasSuffix(name, "sub-agent") {
				counted = 1
			}
			if got := r.s.ToolCalls - calls; got != counted {
				t.Errorf("%s, %s: counted %d calls, want %d", name, finish, got, counted)
			}
		}

		// A resumed session stays idle until it really works again.
		r := in(t, StateWorking)
		r.pre("Bash", "cut")
		r.apply(hookproto.EventSessionEnd)
		r.apply(hookproto.EventSessionStart, source("resume"))
		r.apply(finish, tool("Bash"), use("cut"))
		if r.s.State != StateIdle {
			t.Errorf("%s after resume: %s", finish, r.s.State)
		}
		r.pre("Bash", "next")
		r.want(StateWorking)
	}
}

func TestNewActivityReopensAnEndedSession(t *testing.T) {
	for name, c := range map[string]struct {
		event string
		opts  []opt
		want  State
	}{
		"unseen call":       {hookproto.EventPostToolUse, []opt{tool("Bash"), use("unseen")}, StateWorking},
		"unseen failure":    {hookproto.EventPostToolUseFailure, []opt{tool("Bash"), use("unseen")}, StateWorking},
		"unseen denial":     {hookproto.EventPermissionDenied, []opt{tool("Bash"), use("unseen")}, StateWorking},
		"call without ID":   {hookproto.EventPostToolUse, []opt{tool("Bash")}, StateWorking},
		"new call":          {hookproto.EventPreToolUse, []opt{tool("Bash"), use("next")}, StateWorking},
		"new prompt":        {hookproto.EventUserPromptSubmit, nil, StateWorking},
		"resume":            {hookproto.EventSessionStart, []opt{source("resume")}, StateIdle},
		"stop":              {hookproto.EventStop, nil, StateIdle},
		"sub-agent's call":  {hookproto.EventPostToolUse, []opt{agent("a1"), tool("Bash"), use("unseen")}, StateWorking},
		"another sub-agent": {hookproto.EventSubagentStart, []opt{agent("a2")}, StateWorking},
	} {
		r := in(t, StateWorking)
		r.pre("Bash", "cut")
		r.apply(hookproto.EventSessionEnd)
		r.apply(c.event, c.opts...)
		if r.s.State != c.want {
			t.Errorf("%s: %s, want %s", name, r.s.State, c.want)
		}
	}
}

// A timeout or a revoked key only guesses that the session is over, so a call
// finishing afterwards shows that it is alive.
func TestCallEndedAfterAGuessedEndReopens(t *testing.T) {
	sweep := func(r *rig) { r.wait(WaitingEndAfter).sweep() }
	revoke := func(r *rig) { End(r.s, r.now) }
	for name, end := range map[string]func(r *rig){"timeout": sweep, "end": revoke} {
		for who, by := range map[string][]opt{"main agent": nil, "sub-agent": {agent("a1")}} {
			r := in(t, StateWorking)
			if by != nil {
				r.apply(hookproto.EventSubagentStart, by...)
			}
			r.pre("Bash", "b1", by...)
			r.ask("Bash", by...)
			end(r)
			r.want(StateEnded)
			r.post("Bash", "b1", by...)
			if r.s.State != StateWorking {
				t.Errorf("%s, %s: %s", name, who, r.s.State)
			}
		}
	}

	// A start that arrives after a timeout was not overtaken by any end.
	r := in(t, StateIdle)
	sent := r.client()
	r.wait(idleEnd).sweep()
	r.want(StateEnded)
	r.pre("Bash", "b1", sentAt(sent))
	r.post("Bash", "b1")
	r.want(StateWorking)
}

// The start of a call may arrive after the event that closed it. Its finish is
// then as late as that of a call that was open at the time.
func TestOvertakenStartIsClosed(t *testing.T) {
	for end, want := range map[string]State{
		hookproto.EventSessionEnd: StateEnded,
		hookproto.EventInterrupt:  StateIdle,
	} {
		for who, by := range map[string][]opt{"main agent": nil, "sub-agent": {agent("a1")}} {
			r := in(t, StateWorking)
			if by != nil {
				r.pre("Agent", "call")
				r.apply(hookproto.EventSubagentStart, by...)
			}
			sent := r.client().Add(500 * time.Millisecond)
			r.apply(end)
			r.pre("Bash", "b1", append([]opt{sentAt(sent)}, by...)...)
			r.post("Bash", "b1", by...)
			if r.s.State != want || r.s.running() || len(r.s.Tools) != 0 {
				t.Errorf("%s, %s: %s %+v %+v", end, who, r.s.State, r.s.Tools, r.s.Subagents)
			}
		}
	}

	// A new prompt overtakes a start too, but its turn goes on.
	r := in(t, StateWorking)
	sent := r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventUserPromptSubmit)
	r.pre("Bash", "b1", sentAt(sent))
	r.wait(UnconfirmedAfter).sweep()
	r.want(StateQuiet)
	r.post("Bash", "b1")
	r.want(StateWorking)
}

// The reminder is given once, so a call that is over must not use it up.
func TestCutOffCallIsNotReminded(t *testing.T) {
	for _, end := range []string{hookproto.EventInterrupt, hookproto.EventSessionEnd} {
		r := in(t, StateWorking)
		for i := range reminderAfter - 1 {
			r.pre("Bash", strconv.Itoa(i))
			r.post("Bash", strconv.Itoa(i))
		}
		r.pre("Bash", "cut")
		r.apply(end)
		if reply, _ := r.apply(hookproto.EventPostToolUse, tool("Bash"), use("cut")); reply.Context != "" || r.s.Reminded {
			t.Errorf("%s: reminded on a closed call: %q", end, reply.Context)
		}
		r.apply(hookproto.EventUserPromptSubmit)
		r.pre("Bash", "next")
		if reply, _ := r.apply(hookproto.EventPostToolUse, tool("Bash"), use("next")); reply.Context != ReminderText {
			t.Errorf("%s: no reminder with the next call: %q", end, reply.Context)
		}
	}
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
