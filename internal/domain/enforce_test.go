package domain

import (
	"strings"
	"testing"

	"fleetwork/internal/hookproto"
)

// toolCall is one finished tool call.
func (r *rig) toolCall(opts ...opt) hookproto.Reply {
	r.t.Helper()
	reply, _ := r.apply(hookproto.EventPostToolUse, append([]opt{tool("Bash")}, opts...)...)

	return reply
}

func (r *rig) quietCalls(n int, opts ...opt) {
	r.t.Helper()
	for i := range n {
		if reply := r.toolCall(opts...); reply.Context != "" {
			r.t.Fatalf("unexpected context at call %d: %q", i+1, reply.Context)
		}
	}
}

func TestStartContext(t *testing.T) {
	for _, src := range []string{"startup", "resume", "clear", "compact", "fork"} {
		r := newRig(t)
		reply, _ := r.apply(hookproto.EventSessionStart, source(src))
		if reply.Context != StartText {
			t.Errorf("%s without plan: %q", src, reply.Context)
		}
	}
	r := in(t, StateWorking)
	mustSet(t, r, "Ship it", "one", "two", "three")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"}, ItemUpdate{ID: "p1.2", Status: "in_progress"})
	want := "Current Fleetwork plan \"Ship it\":\np1.2 [in_progress] two\np1.3 [pending] three\nKeep it updated with plan_update."
	for _, src := range []string{"resume", "compact"} {
		reply, _ := r.apply(hookproto.EventSessionStart, source(src))
		if reply.Context != want {
			t.Errorf("%s: %q", src, reply.Context)
		}
	}
}

func TestReminderAtEightFinishedCalls(t *testing.T) {
	r := in(t, StateWorking)
	// Starts and denials are not finished calls.
	for range 20 {
		if reply, _ := r.apply(hookproto.EventPreToolUse, tool("Bash")); reply.Context != "" {
			t.Fatalf("reminder on a start: %q", reply.Context)
		}
		r.apply(hookproto.EventPermissionDenied, tool("Bash"))
	}
	r.quietCalls(6)
	reply, _ := r.apply(hookproto.EventPostToolUseFailure, tool("Bash"))
	if reply.Context != "" {
		t.Fatalf("7th call: %q", reply.Context)
	}
	if reply := r.toolCall(); reply.Context != ReminderText {
		t.Fatalf("8th call: %q", reply.Context)
	}
	r.quietCalls(20) // once
	r.apply(hookproto.EventUserPromptSubmit)
	r.quietCalls(20) // a new prompt alone does not re-arm
}

func TestReminderRearmsAfterFinishedPlan(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "one")
	r.quietCalls(10) // an open plan needs no reminder
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"})
	r.quietCalls(10) // wrapping up in the same turn
	r.apply(hookproto.EventUserPromptSubmit)
	r.quietCalls(7)
	if reply := r.toolCall(); reply.Context != ReminderText {
		t.Fatalf("after re-arm: %q", reply.Context)
	}
	r.apply(hookproto.EventUserPromptSubmit)
	r.quietCalls(10)
}

func TestReminderNotInPlanMode(t *testing.T) {
	r := in(t, StateWorking)
	r.quietCalls(12, mode("plan"))
	if reply := r.toolCall(mode("default")); reply.Context != ReminderText {
		t.Fatalf("after plan mode: %q", reply.Context)
	}
}

func TestReminderIgnoresSubagents(t *testing.T) {
	r := in(t, StateWorking)
	r.quietCalls(30, agent("a1"))
	r.quietCalls(7)
	r.quietCalls(3, agent("a1"))
	if r.s.ToolCalls != 7 || r.s.CallsSincePlan != 7 {
		t.Fatalf("counts include sub-agents: %d %d", r.s.ToolCalls, r.s.CallsSincePlan)
	}
}

func stopReply(t *testing.T, r *rig, opts ...opt) string {
	t.Helper()
	reply, _ := r.apply(hookproto.EventStop, opts...)

	return reply.Block
}

func TestStopBlock(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "one", "two")
	if block := stopReply(t, r); block != "" {
		t.Fatalf("blocked with only pending items: %q", block)
	}
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"}, ItemUpdate{ID: "p1.2", Status: "in_progress"})
	r.apply(hookproto.EventUserPromptSubmit)
	block := stopReply(t, r)
	want := "Fleetwork items still in progress: p1.1, p1.2. Call plan_update to set each to done, or to blocked if it waits for the user or something else, then stop. Do not continue working because of this message."
	if block != want {
		t.Fatalf("block = %q", block)
	}
	r.want(StateWorking)
	if block := stopReply(t, r); block != "" {
		t.Errorf("blocked twice in one turn: %q", block)
	}
	r.want(StateIdle)
	r.apply(hookproto.EventUserPromptSubmit)
	if stopReply(t, r) == "" {
		t.Error("not blocked in the next turn")
	}
}

func TestStopNotBlocked(t *testing.T) {
	for name, setup := range map[string]func(r *rig) []opt{
		"stop hook active": func(*rig) []opt { return []opt{stopHookActive()} },
		"background tasks": func(*rig) []opt { return []opt{background(1)} },
		"running sub-agent": func(r *rig) []opt {
			r.apply(hookproto.EventSubagentStart, agent("a1"))

			return nil
		},
		"blocked item": func(r *rig) []opt {
			mustUpdate(r.t, r, ItemUpdate{ID: "p1.1", Status: "blocked"})

			return nil
		},
		"sub-agent stop event": func(*rig) []opt { return []opt{agent("a1")} },
		"older event":          func(r *rig) []opt { return []opt{sentAt(r.s.LastClientAt.Add(-1))} },
	} {
		r := in(t, StateWorking)
		mustSet(t, r, "g", "one")
		mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
		if block := stopReply(t, r, setup(r)...); block != "" {
			t.Errorf("%s: blocked: %q", name, block)
		}
	}
	r := in(t, StateWorking)
	if block := stopReply(t, r); strings.TrimSpace(block) != "" {
		t.Errorf("blocked without a plan: %q", block)
	}
}
