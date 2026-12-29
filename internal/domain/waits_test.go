package domain

import (
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

func (r *rig) pre(name, id string, opts ...opt) {
	r.t.Helper()
	r.apply(hookproto.EventPreToolUse, append([]opt{tool(name), use(id)}, opts...)...)
}

func (r *rig) post(name, id string, opts ...opt) {
	r.t.Helper()
	r.apply(hookproto.EventPostToolUse, append([]opt{tool(name), use(id)}, opts...)...)
}

// ask is a permission request, which carries no tool-use ID.
func (r *rig) ask(name string, opts ...opt) {
	r.t.Helper()
	r.apply(hookproto.EventPermissionRequest, append([]opt{tool(name)}, opts...)...)
}

func TestUnrelatedToolsDoNotAnswer(t *testing.T) {
	const question = hookproto.ToolAskUserQuestion

	r := in(t, StateWorking)
	r.pre("Read", "r1")
	r.pre(question, "q1")
	r.post("Read", "r1")
	r.want(StateWaiting)
	r.post(question, "q1")
	r.want(StateWorking)

	r = in(t, StateWorking)
	r.pre("Read", "r1")
	r.pre("WebFetch", "w1")
	r.ask("WebFetch")
	r.post("Read", "r1")
	r.want(StateWaiting)
	r.post("WebFetch", "w1")
	r.want(StateWorking)

	// A sub-agent's question, while the main agent's tool finishes.
	r = in(t, StateWorking)
	r.pre("Bash", "m1")
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.ask("Bash", agent("a1"))
	r.post("Bash", "m1")
	r.want(StateWaiting)
	r.post("Bash", "s1", agent("a1"))
	r.want(StateWorking)

	// Two agents ask; answering one leaves the other.
	r = in(t, StateWorking)
	r.ask("WebFetch")
	r.ask("Bash", agent("a1"))
	r.post("Bash", "s1", agent("a1"))
	r.want(StateWaiting)
	r.post("WebFetch", "w1")
	r.want(StateWorking)
}

func TestLateQuestion(t *testing.T) {
	const question = hookproto.ToolAskUserQuestion

	// Its start was overtaken by a parallel tool's start.
	r := in(t, StateWorking)
	sent := r.client().Add(500 * time.Millisecond)
	r.pre("Read", "r1")
	r.pre(question, "q1", sentAt(sent))
	r.want(StateWaiting)
	r.post("Read", "r1")
	r.want(StateWaiting)
	r.post(question, "q1")
	r.want(StateWorking)

	// Already answered, or from a turn that is over.
	r = in(t, StateWorking)
	sent = r.client()
	r.post(question, "q1")
	r.pre(question, "q1", sentAt(sent))
	r.want(StateWorking)
	for _, end := range []string{hookproto.EventStop, hookproto.EventUserPromptSubmit} {
		r = in(t, StateWorking)
		sent = r.client()
		r.apply(end)
		state := r.s.State
		r.pre(question, "q1", sentAt(sent))
		r.want(state)
	}
}

func TestQuestionReportedTwice(t *testing.T) {
	const question = hookproto.ToolAskUserQuestion
	for name, order := range map[string][]string{
		"start first":   {hookproto.EventPreToolUse, hookproto.EventPermissionRequest},
		"request first": {hookproto.EventPermissionRequest, hookproto.EventPreToolUse},
	} {
		r := in(t, StateWorking)
		for _, event := range order {
			if event == hookproto.EventPreToolUse {
				r.pre(question, "q1")
			} else {
				r.ask(question)
			}
		}
		r.apply(hookproto.EventNotification, notification("permission_prompt"))
		r.post(question, "q1")
		if r.s.State != StateWorking {
			t.Errorf("%s: %s %+v", name, r.s.State, r.s.Waits)
		}
	}
}

func TestStaleFinishDoesNotAnswerANewerRequest(t *testing.T) {
	r := in(t, StateWorking)
	sent := r.client().Add(500 * time.Millisecond)
	r.ask("Bash")
	r.post("Bash", "old", sentAt(sent))
	r.want(StateWaiting)
}

func TestWaitsWithoutATool(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"))
	r.want(StateWaiting)
	r.post("Read", "s1", agent("a1"))
	r.want(StateWaiting)
	r.pre("Read", "r1")
	r.want(StateWorking)

	// One of a sub-agent is answered by its own tools, not by the main agent's.
	r = in(t, StateWorking)
	r.pre("mcp__x__y", "s1", agent("a1"))
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"), agent("a1"))
	r.pre("Read", "r1")
	r.post("Read", "r1")
	r.want(StateWaiting)
	r.post("mcp__x__y", "s1", agent("a1"))
	r.want(StateWorking)
}

// An MCP server's dialog is a question of its own, also while another is open.
func TestDialogBesideAnotherQuestion(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "s1", agent("a1"))
	r.ask("Bash", agent("a1"))
	r.pre("mcp__x__y", "m1")
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"))
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"))
	r.post("Bash", "s1", agent("a1"))
	r.want(StateWaiting)
	r.post("mcp__x__y", "m1")
	r.want(StateWorking)

	// The call was allowed before it opened the dialog, and is still listed.
	r = in(t, StateWorking)
	r.pre("mcp__x__y", "s1", agent("a1"))
	r.ask("mcp__x__y", agent("a1"))
	r.apply(hookproto.EventNotification, notification("elicitation_dialog"))
	if len(r.s.Waits) != 1 {
		t.Errorf("waits: %+v", r.s.Waits)
	}
	r.post("mcp__x__y", "s1", agent("a1"))
	r.want(StateWorking)
}

// A main turn change answers only the main agent's questions: a background
// sub-agent goes on and still needs the user.
func TestMainTurnChangesKeepSubagentQuestions(t *testing.T) {
	for event, want := range map[string]State{
		hookproto.EventUserPromptSubmit: StateWaiting,
		hookproto.EventStop:             StateWaiting,
		hookproto.EventStopFailure:      StateWaiting,
		hookproto.EventInterrupt:        StateWaiting,
		hookproto.EventSessionEnd:       StateEnded,
	} {
		r := in(t, StateWorking)
		r.ask("Bash")
		r.ask("Bash", agent("a1"))
		r.apply(event)
		left := 1
		if want == StateEnded {
			left = 0
		}
		if r.s.State != want || len(r.s.Waits) != left {
			t.Errorf("%s: %s %+v", event, r.s.State, r.s.Waits)
		}
	}

	// The main agent's own question is answered by each of them.
	r := in(t, StateWaiting)
	r.apply(hookproto.EventStop)
	r.want(StateIdle)

	r = in(t, StateWorking)
	r.ask("Bash", agent("a1"))
	r.apply(hookproto.EventSessionStart, source("resume"))
	r.want(StateIdle)

	r = in(t, StateWaiting)
	End(r.s, r.now)
	if len(r.s.Waits) != 0 {
		t.Errorf("ended: %+v", r.s.Waits)
	}
}

func TestSubagentQuestionOutlivesStop(t *testing.T) {
	setup := func() *rig {
		r := in(t, StateWorking)
		mustSet(t, r, "g", "a")
		mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.pre("Bash", "s1", agent("a1"))
		r.ask("Bash", agent("a1"))

		return r
	}
	r := setup()
	if reply, _ := r.apply(hookproto.EventStop); reply.Block != "" {
		t.Errorf("blocked: %q", reply.Block)
	}
	r.want(StateWaiting)
	// Answered, it works on, and the session is idle once it stops.
	r.post("Bash", "s1", agent("a1"))
	r.want(StateWorking)
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateIdle)

	r = setup()
	r.apply(hookproto.EventUserPromptSubmit)
	r.want(StateWaiting)
	r.post("Bash", "s1", agent("a1"))
	r.want(StateWorking)

	r = setup()
	r.apply(hookproto.EventStop)
	r.wait(24 * time.Hour)
	r.sweep()
	r.want(StateEnded)
	if len(r.s.Waits) != 0 {
		t.Errorf("waits left: %+v", r.s.Waits)
	}
}

// A sub-agent that waits for the user is silent for as long as the user is away,
// so its question lasts as long as one of the main agent.
func TestSubagentQuestionOutlivesItsTimeouts(t *testing.T) {
	for name, withTool := range map[string]bool{"tool in flight": true, "start lost": false} {
		t.Run(name, func(t *testing.T) {
			r := in(t, StateWorking)
			r.apply(hookproto.EventSubagentStart, agent("a1"))
			if withTool {
				r.pre("Bash", "s1", agent("a1"))
			}
			r.ask("Bash", agent("a1"))
			for range 23 {
				r.wait(time.Hour)
				r.sweep()
				r.want(StateWaiting)
			}
			r.wait(time.Hour)
			r.sweep()
			r.want(StateEnded)
		})
	}
}

// A declined question is closed by the agent's later calls, also when the
// client's clock was set back while it was open.
func TestDeclinedAcrossAClockSetBack(t *testing.T) {
	r := in(t, StateWorking)
	r.pre("Bash", "t1")
	r.ask("Bash")
	r.skew = -10 * time.Minute
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Read"), use("t2"))
	r.want(StateWaiting)
	r.wait(declinedAfter)
	r.pre("Read", "t3")
	r.want(StateWorking)
	r.wantTools("t2", "t3")
}
