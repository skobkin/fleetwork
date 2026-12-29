package domain

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

const idleEnd = 4 * time.Hour

var epoch = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

// rig drives one session with a fake server clock. skew is the offset of the
// client's clock from the server's.
type rig struct {
	t    *testing.T
	s    *Session
	now  time.Time
	skew time.Duration
}

type opt func(*hookproto.Event)

func agent(id string) opt {
	return func(e *hookproto.Event) { e.AgentID, e.AgentType = id, "general-purpose" }
}
func tool(name string) opt      { return func(e *hookproto.Event) { e.Tool = name } }
func use(id string) opt         { return func(e *hookproto.Event) { e.ToolUseID = id } }
func source(s string) opt       { return func(e *hookproto.Event) { e.Source = s } }
func background(n int) opt      { return func(e *hookproto.Event) { e.BackgroundTasks = n } }
func mode(m string) opt         { return func(e *hookproto.Event) { e.PermissionMode = m } }
func notification(n string) opt { return func(e *hookproto.Event) { e.Notification = n } }
func stopHookActive() opt       { return func(e *hookproto.Event) { e.StopHookActive = true } }
func sentAt(at time.Time) opt   { return func(e *hookproto.Event) { e.At = at } }

func newRig(t *testing.T) *rig {
	t.Helper()

	return &rig{t: t, s: &Session{MachineID: 1, Harness: "claude", HarnessSessionID: "s1"}, now: epoch}
}

func (r *rig) wait(d time.Duration) *rig {
	r.now = r.now.Add(d)

	return r
}

// client is the client's clock now.
func (r *rig) client() time.Time { return r.now.Add(r.skew) }

func (r *rig) apply(name string, opts ...opt) (hookproto.Reply, []Change) {
	r.t.Helper()
	r.wait(time.Second)
	e := hookproto.Event{
		V: 1, Harness: "claude", Event: name, At: r.client(), SessionID: "s1",
		CWD: "/src/x", Project: "x", Branch: "main", Model: "m1",
	}
	for _, o := range opts {
		o(&e)
	}

	return ApplyEvent(r.s, e, r.now)
}

func (r *rig) sweep() []Change { return Sweep(r.s, r.now, idleEnd) }

func (r *rig) want(state State) {
	r.t.Helper()
	if r.s.State != state {
		r.t.Fatalf("state = %q, want %q", r.s.State, state)
	}
}

func (r *rig) wantTools(ids ...string) {
	r.t.Helper()
	var got []string
	for _, tl := range r.s.Tools {
		got = append(got, tl.ID)
	}
	if !slices.Equal(got, ids) {
		r.t.Fatalf("tools in flight = %v, want %v", got, ids)
	}
}

// in puts a fresh session into the given state.
func in(t *testing.T, state State) *rig {
	t.Helper()
	r := newRig(t)
	r.apply(hookproto.EventSessionStart, source("startup"))
	switch state {
	case StateIdle:
	case StateWorking:
		r.apply(hookproto.EventUserPromptSubmit)
	case StateWaiting:
		r.apply(hookproto.EventUserPromptSubmit)
		r.apply(hookproto.EventPermissionRequest, tool("Bash"))
	case StateEnded:
		r.apply(hookproto.EventSessionEnd)
	}
	r.want(state)

	return r
}

func kinds(changes []Change) []string {
	var out []string
	for _, c := range changes {
		out = append(out, c.Kind)
	}

	return out
}

func TestRegistration(t *testing.T) {
	r := newRig(t)
	_, changes := r.apply(hookproto.EventSessionStart, source("startup"))
	r.want(StateIdle)
	s := r.s
	if !s.StartedAt.Equal(r.now) || !s.LastEventAt.Equal(r.now) || !s.LastChangeAt.Equal(r.now) {
		t.Errorf("timestamps: %v %v %v", s.StartedAt, s.LastEventAt, s.LastChangeAt)
	}
	if s.CWD != "/src/x" || s.Project != "x" || s.Branch != "main" || s.Model != "m1" {
		t.Errorf("identity: %+v", s)
	}
	if !slices.Contains(kinds(changes), ChangeSessionStarted) || !changes[0].At.Equal(r.now) {
		t.Errorf("changes: %+v", changes)
	}

	// Any event registers a missed session.
	r = newRig(t)
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"))
	r.want(StateWorking)
	r = newRig(t)
	r.apply("SomethingNew")
	r.want(StateIdle)
}

// TestEventTable covers every row of the spec's event table from each state.
func TestEventTable(t *testing.T) {
	// keep means the state does not change.
	const keep State = ""
	rows := []struct {
		name  string
		event string
		opts  []opt
		want  State
	}{
		{"start startup", hookproto.EventSessionStart, []opt{source("startup")}, StateIdle},
		{"start resume", hookproto.EventSessionStart, []opt{source("resume")}, StateIdle},
		{"start clear", hookproto.EventSessionStart, []opt{source("clear")}, StateIdle},
		{"start fork", hookproto.EventSessionStart, []opt{source("fork")}, StateIdle},
		{"start compact", hookproto.EventSessionStart, []opt{source("compact")}, keep},
		{"prompt", hookproto.EventUserPromptSubmit, nil, StateWorking},
		{"pre tool", hookproto.EventPreToolUse, []opt{tool("Bash"), use("t1")}, StateWorking},
		{"ask user", hookproto.EventPreToolUse, []opt{tool("AskUserQuestion"), use("t1")}, StateWaiting},
		{"post tool", hookproto.EventPostToolUse, []opt{tool("Bash"), use("t1")}, StateWorking},
		{"tool failure", hookproto.EventPostToolUseFailure, []opt{tool("Bash"), use("t1")}, StateWorking},
		{"permission", hookproto.EventPermissionRequest, []opt{tool("Bash")}, StateWaiting},
		{"permission denied", hookproto.EventPermissionDenied, []opt{tool("Bash"), use("t1")}, StateWorking},
		{"notify permission", hookproto.EventNotification, []opt{notification("permission_prompt")}, StateWaiting},
		{"notify elicitation", hookproto.EventNotification, []opt{notification("elicitation_dialog")}, StateWaiting},
		{"notify elicitation by URL", hookproto.EventNotification, []opt{notification("elicitation_url_dialog")}, StateWaiting},
		{"notify input", hookproto.EventNotification, []opt{notification("agent_needs_input")}, StateWaiting},
		{"notify other", hookproto.EventNotification, []opt{notification("idle_prompt")}, keep},
		{"subagent start", hookproto.EventSubagentStart, []opt{agent("a1")}, StateWorking},
		{"unknown subagent stop", hookproto.EventSubagentStop, []opt{agent("nobody")}, keep},
		{"stop", hookproto.EventStop, nil, StateIdle},
		{"stop with background", hookproto.EventStop, []opt{background(1)}, StateWorking},
		{"stop failure", hookproto.EventStopFailure, nil, StateIdle},
		{"interrupt", hookproto.EventInterrupt, nil, StateIdle},
		{"session end", hookproto.EventSessionEnd, nil, StateEnded},
		{"unknown", "PreCompact", nil, keep},
	}
	for _, from := range []State{StateIdle, StateWorking, StateWaiting, StateEnded} {
		for _, row := range rows {
			// An unrelated tool or sub-agent must not hide a pending question.
			want := row.want
			if from == StateWaiting && (row.name == "pre tool" || row.event == hookproto.EventSubagentStart) {
				want = keep
			}
			r := in(t, from)
			before := r.s.LastChangeAt
			r.apply(row.event, row.opts...)
			if want == keep {
				want = from
				// An ended session is reopened by any new event but a SubagentStop.
				if from == StateEnded && row.event != hookproto.EventSubagentStop {
					want = StateIdle
				}
			}
			if r.s.State != want {
				t.Errorf("%s from %s: %s, want %s", row.name, from, r.s.State, want)
			}
			if !r.s.LastEventAt.Equal(r.now) {
				t.Errorf("%s from %s: activity not recorded", row.name, from)
			}
			if changed := r.s.LastChangeAt.After(before); changed != (r.s.State != from) {
				t.Errorf("%s from %s: LastChangeAt moved = %v", row.name, from, changed)
			}
			if (r.s.EndedAt != nil) != (r.s.State == StateEnded) {
				t.Errorf("%s from %s: EndedAt = %v", row.name, from, r.s.EndedAt)
			}
		}
	}
}

func TestFullCycle(t *testing.T) {
	r := newRig(t)
	for _, step := range []struct {
		event string
		opts  []opt
		want  State
	}{
		{hookproto.EventSessionStart, []opt{source("startup")}, StateIdle},
		{hookproto.EventUserPromptSubmit, nil, StateWorking},
		{hookproto.EventPreToolUse, []opt{tool("Bash"), use("t1")}, StateWorking},
		{hookproto.EventPermissionRequest, []opt{tool("Bash")}, StateWaiting},
		{hookproto.EventPostToolUse, []opt{tool("Bash"), use("t1")}, StateWorking},
		{hookproto.EventStop, nil, StateIdle},
		{hookproto.EventSessionEnd, nil, StateEnded},
		{hookproto.EventUserPromptSubmit, nil, StateWorking},
	} {
		_, changes := r.apply(step.event, step.opts...)
		r.want(step.want)
		if step.event == hookproto.EventStop && !slices.Contains(kinds(changes), ChangeState) {
			t.Errorf("no state change recorded: %+v", changes)
		}
	}
	if r.s.ToolCalls != 1 {
		t.Errorf("ToolCalls = %d", r.s.ToolCalls)
	}
}

func TestParallelTools(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"))
	started := r.now
	r.apply(hookproto.EventPreToolUse, tool("Read"), use("t2"))
	r.wantTools("t1", "t2")
	if !r.s.Tools[0].StartedAt.Equal(started) || r.s.Tools[0].Name != "Bash" {
		t.Fatalf("tool: %+v", r.s.Tools[0])
	}
	r.apply(hookproto.EventPostToolUse, tool("Read"), use("t2"))
	r.wantTools("t1")
	r.wait(20 * time.Minute)
	r.sweep()
	r.want(StateWorking)
	r.apply(hookproto.EventPostToolUseFailure, tool("Bash"), use("t1"))
	r.wantTools()
	if r.s.ToolCalls != 2 || r.s.CallsSincePlan != 2 {
		t.Errorf("calls: %d %d", r.s.ToolCalls, r.s.CallsSincePlan)
	}
}

func TestToolWithoutID(t *testing.T) {
	r := in(t, StateIdle)
	r.apply(hookproto.EventPreToolUse, tool("Bash"))
	r.want(StateWorking)
	r.wantTools()
	r.apply(hookproto.EventPostToolUse, tool("Bash"))
	if r.s.ToolCalls != 1 || len(r.s.FinishedTools) != 0 {
		t.Errorf("calls %d, finished %v", r.s.ToolCalls, r.s.FinishedTools)
	}
}

func TestFinishBeforeStart(t *testing.T) {
	r := in(t, StateWorking)
	startedAt := r.client()
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"))
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"), sentAt(startedAt))
	r.wantTools()
	if !r.s.LastEventAt.Equal(r.now) {
		t.Error("late start is still activity")
	}
	// A late question that was already answered doesn't pin the session.
	r.apply(hookproto.EventPostToolUse, tool("AskUserQuestion"), use("q"))
	r.apply(hookproto.EventPreToolUse, tool("AskUserQuestion"), use("q"))
	r.want(StateWorking)
	r.wantTools()
}

func TestLateStart(t *testing.T) {
	r := in(t, StateWorking)
	startedAt := r.client()
	r.apply(hookproto.EventPermissionRequest, tool("Bash"))
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"), sentAt(startedAt))
	// Older than the permission request: no state change, but the tool is tracked.
	r.want(StateWaiting)
	r.wantTools("t1")

	for _, end := range []string{
		hookproto.EventStop, hookproto.EventStopFailure, hookproto.EventInterrupt, hookproto.EventSessionEnd,
	} {
		r := in(t, StateWorking)
		startedAt := r.client()
		r.apply(end)
		state := r.s.State
		r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"), sentAt(startedAt))
		r.want(state)
		r.wantTools()
	}

	// A new turn's start is tracked.
	r = in(t, StateWorking)
	r.apply(hookproto.EventStop)
	r.apply(hookproto.EventUserPromptSubmit)
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t2"))
	r.wantTools("t2")
}

func TestDeniedTool(t *testing.T) {
	r := in(t, StateWorking)
	startedAt := r.client()
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"))
	r.apply(hookproto.EventPreToolUse, tool("Read"), use("t2"))
	r.apply(hookproto.EventPermissionDenied, tool("Bash"), use("t1"))
	r.wantTools("t2")
	if r.s.ToolCalls != 0 {
		t.Errorf("a denied tool was not run: %d", r.s.ToolCalls)
	}
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"), sentAt(startedAt))
	r.wantTools("t2")
}

func TestClearingTools(t *testing.T) {
	setup := func() *rig {
		r := in(t, StateWorking)
		r.apply(hookproto.EventPreToolUse, tool("Task"), use("main"))
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Read"), use("s1"))
		r.apply(hookproto.EventSubagentStart, agent("a2"))
		r.apply(hookproto.EventPreToolUse, agent("a2"), tool("Bash"), use("s2"))

		return r
	}
	for event, want := range map[string][]string{
		hookproto.EventUserPromptSubmit: nil,
		hookproto.EventStop:             {"s1", "s2"},
		hookproto.EventStopFailure:      nil,
		hookproto.EventInterrupt:        nil,
		hookproto.EventSessionEnd:       nil,
	} {
		r := setup()
		r.apply(event)
		t.Run(event, func(t *testing.T) {
			r.t = t
			r.wantTools(want...)
		})
	}
	r := setup()
	before := r.client()
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.wantTools("main", "s2")
	// A start of the stopped sub-agent that arrives late is ignored.
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Read"), use("s3"), sentAt(before))
	r.wantTools("main", "s2")
	if r.s.Subagents[0].EndedAt == nil {
		t.Error("late start revived the sub-agent")
	}
}

func TestFinishedToolsAndToolsAreBounded(t *testing.T) {
	r := in(t, StateWorking)
	for i := range 100 {
		r.apply(hookproto.EventPostToolUse, tool("Bash"), use(fmt.Sprintf("t%d", i)))
	}
	if len(r.s.FinishedTools) != MaxFinishedTools || r.s.FinishedTools[0] != "t36" || r.s.ToolCalls != 100 {
		t.Errorf("%d finished, first %q", len(r.s.FinishedTools), r.s.FinishedTools[0])
	}
	for i := range MaxTools + 10 {
		r.apply(hookproto.EventPreToolUse, tool("Bash"), use(fmt.Sprintf("u%d", i)))
	}
	// A repeated start does not add the tool twice.
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("u20"))
	if len(r.s.Tools) != MaxTools {
		t.Errorf("%d tools in flight", len(r.s.Tools))
	}
}

func TestCurrentTool(t *testing.T) {
	r := in(t, StateWorking)
	if _, ok := CurrentTool(r.s); ok {
		t.Error("no tool yet")
	}
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Read"), use("s1"))
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Grep"), use("s2"))
	if got, ok := CurrentTool(r.s); !ok || got.ID != "s1" {
		t.Errorf("longest-running sub-agent tool: %+v", got)
	}
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("m1"))
	r.apply(hookproto.EventPreToolUse, tool("Task"), use("m2"))
	if got, ok := CurrentTool(r.s); !ok || got.ID != "m1" {
		t.Errorf("longest-running main tool: %+v", got)
	}
}

func TestSubagents(t *testing.T) {
	r := in(t, StateWorking)
	reply, changes := r.apply(hookproto.EventSubagentStart, agent("a1"))
	if reply.Context != SubagentText || !slices.Contains(kinds(changes), ChangeSubagentStarted) {
		t.Errorf("start: %+v %+v", reply, changes)
	}
	// A tool event of an unknown sub-agent registers it.
	r.apply(hookproto.EventPreToolUse, agent("a2"), tool("Read"), use("s1"))
	if len(r.s.Subagents) != 2 || r.s.Subagents[0].Type != "general-purpose" {
		t.Fatalf("subagents: %+v", r.s.Subagents)
	}
	r.apply(hookproto.EventPostToolUse, agent("a2"), tool("Read"), use("s1"))
	if r.s.ToolCalls != 0 || r.s.CallsSincePlan != 0 {
		t.Errorf("sub-agent calls counted: %d", r.s.ToolCalls)
	}
	_, changes = r.apply(hookproto.EventSubagentStop, agent("a1"))
	if r.s.Subagents[0].EndedAt == nil || !slices.Contains(kinds(changes), ChangeSubagentEnded) {
		t.Errorf("stop: %+v", r.s.Subagents[0])
	}
	// Without a background list (Codex) a running sub-agent keeps the session
	// working after the turn, until it stops.
	r.apply(hookproto.EventStop)
	r.want(StateWorking)
	r.apply(hookproto.EventSubagentStop, agent("a2"))
	r.want(StateIdle)
	// An interrupt ends the ones the main agent waits for.
	r.apply(hookproto.EventPreToolUse, tool("Agent"), use("call"))
	r.apply(hookproto.EventSubagentStart, agent("a3"))
	r.apply(hookproto.EventInterrupt)
	if r.s.Subagents[2].EndedAt == nil {
		t.Error("interrupt left a sub-agent running")
	}
}

func TestSubagentsDoNotHideWaiting(t *testing.T) {
	r := in(t, StateWaiting) // the main agent asks
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Read"), use("s1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"), use("s1"))
	r.want(StateWaiting)

	r = in(t, StateWorking)
	r.apply(hookproto.EventPermissionRequest, agent("a1"), tool("Bash"))
	r.apply(hookproto.EventNotification, notification("permission_prompt"))
	r.apply(hookproto.EventPostToolUse, agent("a2"), tool("Read"), use("s2"))
	r.want(StateWaiting)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Bash"), use("s3"))
	r.want(StateWorking)

	r.apply(hookproto.EventPermissionRequest, agent("a1"), tool("Bash"))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateWorking)
}

func TestSubagentLimit(t *testing.T) {
	r := in(t, StateWorking)
	for i := range MaxSubagents + 20 {
		id := fmt.Sprintf("a%d", i)
		r.apply(hookproto.EventSubagentStart, agent(id))
		r.apply(hookproto.EventSubagentStop, agent(id))
	}
	if len(r.s.Subagents) != MaxSubagents {
		t.Errorf("%d sub-agents kept", len(r.s.Subagents))
	}
}

func TestOlderEvents(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventStop)
	last := r.s.LastClientAt
	old := sentAt(last.Add(-time.Second))
	reply, _ := r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"), old)
	r.want(StateIdle)
	if r.s.ToolCalls != 1 || !r.s.LastEventAt.Equal(r.now) || !r.s.LastClientAt.Equal(last) || reply.Block != "" {
		t.Errorf("activity not counted: %d %v", r.s.ToolCalls, r.s.LastEventAt)
	}
	// A session's end counts even if it is older than the end of a turn.
	r.apply(hookproto.EventSessionEnd, old)
	r.want(StateEnded)
	// A late event does not reopen an ended session.
	r.apply(hookproto.EventSessionEnd)
	old = sentAt(r.s.LastClientAt.Add(-time.Second))
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t2"), old)
	r.want(StateEnded)
}

func TestClientClock(t *testing.T) {
	r := newRig(t)
	r.skew = -5 * time.Hour
	r.apply(hookproto.EventSessionStart, source("startup"))
	r.apply(hookproto.EventUserPromptSubmit)
	r.want(StateWorking)
	r.wait(15 * time.Minute)
	r.sweep()
	r.want(StateQuiet)
	r.apply(hookproto.EventUserPromptSubmit)
	r.want(StateWorking)

	// Jumping back more than five minutes starts a new baseline.
	r.apply(hookproto.EventStop)
	r.skew = -9 * time.Hour
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"))
	r.want(StateWorking)
	r.wantTools("t1")
	r.apply(hookproto.EventStop)
	r.want(StateIdle)
	r.apply(hookproto.EventUserPromptSubmit)
	r.want(StateWorking)
	// Jumping back less than that looks like reordering.
	r.skew -= 4 * time.Minute
	r.apply(hookproto.EventStop)
	r.want(StateWorking)
}

// A prompt timed by the old clock must not hold off a session end of the new one.
func TestClockSetBackForgetsThePrompt(t *testing.T) {
	r := in(t, StateWorking)
	r.skew = -9 * time.Hour
	r.apply(hookproto.EventPostToolUse, tool("Bash"), use("t1"))
	r.apply(hookproto.EventSessionEnd, sentAt(r.client().Add(-10*time.Millisecond)))
	r.want(StateEnded)
}

// A sub-agent may be the first to report after the client's clock was set back.
// The main agent has been heard before, so its directory stays.
func TestClockSetBackKeepsTheDirectory(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.skew = -10 * time.Minute
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Bash"), use("t1"))
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t2"), func(e *hookproto.Event) {
		e.CWD, e.Project = "/src/y", "y"
	})
	if r.s.CWD != "/src/x" || r.s.Project != "x" {
		t.Errorf("directory %q, project %q", r.s.CWD, r.s.Project)
	}
	r.apply(hookproto.EventStop)
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateIdle)
}

func TestSweepQuiet(t *testing.T) {
	r := in(t, StateWorking)
	r.wait(15*time.Minute - time.Second)
	if changes := r.sweep(); len(changes) != 0 || Unconfirmed(r.s, r.now) {
		t.Fatalf("too early: %+v", changes)
	}
	r.wait(time.Second)
	changes := r.sweep()
	r.want(StateQuiet)
	if !slices.Contains(kinds(changes), ChangeState) || !r.s.LastChangeAt.Equal(r.now) {
		t.Errorf("changes: %+v", changes)
	}
}

func TestSweepLongRunning(t *testing.T) {
	for name, start := range map[string]func(*rig){
		"tool":       func(r *rig) { r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1")) },
		"background": func(r *rig) { r.apply(hookproto.EventStop, background(2)) },
	} {
		r := in(t, StateWorking)
		start(r)
		r.wait(15 * time.Minute)
		r.sweep()
		if r.s.State != StateWorking || !Unconfirmed(r.s, r.now) {
			t.Errorf("%s at 15 min: %s unconfirmed=%v", name, r.s.State, Unconfirmed(r.s, r.now))
		}
		r.wait(2*time.Hour - 15*time.Minute - time.Second)
		r.sweep()
		if r.s.State != StateWorking {
			t.Errorf("%s before 2 h: %s", name, r.s.State)
		}
		r.wait(time.Second)
		r.sweep()
		if r.s.State != StateQuiet || len(r.s.Tools) != 0 || r.s.BackgroundTasks != 0 || Unconfirmed(r.s, r.now) {
			t.Errorf("%s at 2 h: %+v", name, r.s)
		}
		r.wait(2 * time.Hour)
		r.sweep()
		r.want(StateEnded)
	}
}

func TestSweepSubagentExpiry(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Bash"), use("s1"))
	r.wait(30*time.Minute - time.Second)
	r.sweep()
	if r.s.State != StateWorking || r.s.Subagents[0].EndedAt != nil || !Unconfirmed(r.s, r.now) {
		t.Fatalf("running sub-agent: %s %+v", r.s.State, r.s.Subagents[0])
	}
	r.wait(time.Second)
	changes := r.sweep()
	if r.s.Subagents[0].EndedAt == nil || !slices.Contains(kinds(changes), ChangeSubagentEnded) {
		t.Fatal("sub-agent not finished at 30 min")
	}
	r.wantTools()
	r.want(StateQuiet)

	// After the turn ended, losing the sub-agent leaves the session idle.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop)
	r.wait(30 * time.Minute)
	r.sweep()
	r.want(StateIdle)
}

func TestSweepNeverEndsWhileSubagentRuns(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop)
	Sweep(r.s, r.now.Add(10*time.Minute), time.Minute)
	r.want(StateWorking)
	// Even an idle session is not ended.
	r.s.State = StateIdle
	Sweep(r.s, r.now.Add(10*time.Minute), time.Minute)
	r.want(StateIdle)
}

func TestSweepWaiting(t *testing.T) {
	r := in(t, StateWaiting)
	since := r.now
	if !Pinned(r.s, since.Add(4*time.Hour-time.Second)) || Pinned(r.s, since.Add(4*time.Hour)) {
		t.Error("pinned until 4 h")
	}
	r.wait(24*time.Hour - time.Second)
	r.sweep()
	r.want(StateWaiting)
	if Unconfirmed(r.s, r.now) {
		t.Error("waiting is not unconfirmed")
	}
	r.wait(time.Second)
	r.sweep()
	r.want(StateEnded)
	if Pinned(r.s, r.now) || r.s.EndedAt == nil || !r.s.EndedAt.Equal(r.now) {
		t.Errorf("ended: %+v", r.s.EndedAt)
	}
	if changes := r.wait(time.Hour).sweep(); len(changes) != 0 {
		t.Errorf("ended sessions are not swept: %+v", changes)
	}
}

func TestSweepIdleEnd(t *testing.T) {
	r := in(t, StateIdle)
	r.wait(idleEnd - time.Second)
	r.sweep()
	r.want(StateIdle)
	r.wait(time.Second)
	r.sweep()
	r.want(StateEnded)
}

func TestEnd(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventPreToolUse, tool("Bash"), use("t1"))
	changes := End(r.s, r.now.Add(time.Minute))
	r.want(StateEnded)
	r.wantTools()
	if r.s.EndedAt == nil || r.s.Subagents[0].EndedAt == nil || !slices.Contains(kinds(changes), ChangeState) {
		t.Errorf("%+v %+v", r.s, changes)
	}
	if changes := End(r.s, r.now.Add(time.Hour)); len(changes) != 0 {
		t.Errorf("ended twice: %+v", changes)
	}
}

// The client leaves the project out when Git did not answer in time.
func TestEventWithoutAProject(t *testing.T) {
	unknown := func(e *hookproto.Event) { e.CWD, e.Project, e.Branch = "/src/x/web", "", "" }
	r := in(t, StateWorking)
	r.apply(hookproto.EventPostToolUse, tool("Bash"), unknown)
	if r.s.Project != "x" || r.s.Branch != "main" {
		t.Errorf("project %q, branch %q", r.s.Project, r.s.Branch)
	}

	r = newRig(t)
	r.apply(hookproto.EventSessionStart, unknown)
	if r.s.Project != "web" {
		t.Errorf("project of a new session: %q", r.s.Project)
	}
}

// The resume command goes to the session's directory, so an agent that changes
// its own must not take it along.
func TestDirectoryIsWhereTheSessionStarted(t *testing.T) {
	moved := func(dir string) opt { return func(e *hookproto.Event) { e.CWD = dir } }
	r := in(t, StateWorking)
	r.apply(hookproto.EventPostToolUse, tool("Bash"), moved("/src/x/.claude/worktrees/w"))
	r.apply(hookproto.EventSessionStart, source("compact"), moved("/src/x/web"))
	if r.s.CWD != "/src/x" {
		t.Errorf("after the agent moved: %q", r.s.CWD)
	}
	r.apply(hookproto.EventSessionStart, source("resume"), moved("/src/y"))
	if r.s.CWD != "/src/y" {
		t.Errorf("after a resume elsewhere: %q", r.s.CWD)
	}
}

// After a missed session start a sub-agent may report first, from a worktree of
// its own that is gone once it has finished.
func TestDirectoryIsNotASubagents(t *testing.T) {
	in := func(dir string) opt { return func(e *hookproto.Event) { e.CWD = dir } }
	r := newRig(t)
	r.apply(hookproto.EventPreToolUse, agent("a1"), tool("Bash"), use("t1"), in("/src/x/.claude/worktrees/w"))
	r.apply(hookproto.EventPostToolUse, tool("Bash"), in("/src/x"))
	if r.s.CWD != "/src/x" {
		t.Errorf("after the main agent's first event: %q", r.s.CWD)
	}
	r.apply(hookproto.EventPostToolUse, tool("Bash"), in("/src/x/web"))
	if r.s.CWD != "/src/x" {
		t.Errorf("after the main agent moved: %q", r.s.CWD)
	}
}

// The project belongs to that directory, so a card must not change groups when
// the agent works elsewhere for a while.
func TestProjectIsWhereTheSessionStarted(t *testing.T) {
	at := func(dir, project, branch string) opt {
		return func(e *hookproto.Event) { e.CWD, e.Project, e.Branch = dir, project, branch }
	}
	r := in(t, StateWorking)
	want := func(step, project, branch string) {
		t.Helper()
		if r.s.Project != project || r.s.Branch != branch {
			t.Errorf("%s: project %q, branch %q", step, r.s.Project, r.s.Branch)
		}
	}
	r.apply(hookproto.EventPostToolUse, tool("Bash"), at("/tmp", "tmp", ""))
	want("elsewhere", "x", "main")
	r.apply(hookproto.EventPostToolUse, tool("Bash"), at("/src/x/.claude/worktrees/w", "x", "w"))
	want("in a worktree", "x", "w")
	r.apply(hookproto.EventPostToolUse, tool("Bash"), at("/src/x", "renamed", "main"))
	want("back in the directory", "renamed", "main")
	r.apply(hookproto.EventSessionStart, source("resume"), at("/src/y", "y", "dev"))
	want("after a resume elsewhere", "y", "dev")
}

// The hooks of a closing session run side by side, so a sub-agent's end may
// carry a later time than the session's. It says nothing about the session.
func TestSubagentStopDoesNotReopen(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventSessionEnd)
	r.wait(time.Second)
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateEnded)
	if r.s.EndedAt == nil || r.s.Subagents[0].EndedAt == nil {
		t.Errorf("ended at %v, sub-agents %+v", r.s.EndedAt, r.s.Subagents)
	}

	r.apply(hookproto.EventPostToolUse, tool("Bash"), agent("a1"))
	r.want(StateWorking)
}
