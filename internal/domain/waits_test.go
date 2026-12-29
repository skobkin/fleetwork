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
}

func TestTurnChangesAnswerEverything(t *testing.T) {
	for event, want := range map[string]State{
		hookproto.EventUserPromptSubmit: StateWorking,
		hookproto.EventStop:             StateWorking, // the sub-agent still runs
		hookproto.EventStopFailure:      StateIdle,
		hookproto.EventInterrupt:        StateIdle,
		hookproto.EventSessionEnd:       StateEnded,
	} {
		r := in(t, StateWorking)
		r.ask("Bash")
		r.ask("Bash", agent("a1"))
		r.apply(event)
		if r.s.State != want || len(r.s.Waits) != 0 {
			t.Errorf("%s: %s %+v", event, r.s.State, r.s.Waits)
		}
	}
	r := in(t, StateWaiting)
	End(r.s, r.now)
	if len(r.s.Waits) != 0 {
		t.Errorf("ended: %+v", r.s.Waits)
	}
}
