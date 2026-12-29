package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

func listed(n int, ids ...string) opt {
	return func(e *hookproto.Event) { e.BackgroundTasks, e.BackgroundAgents, e.AgentsListed = n, ids, true }
}
func spawned(id string, inBackground bool) opt {
	return func(e *hookproto.Event) { e.Tool, e.SpawnedAgent, e.SpawnedBackground = "Agent", id, inBackground }
}
func report() opt          { return func(e *hookproto.Event) { e.Report = true } }
func prompt(id string) opt { return func(e *hookproto.Event) { e.PromptID = id } }
func command(name, id string) opt {
	return func(e *hookproto.Event) { e.Command, e.PromptID = name, id }
}

func (r *rig) running() []string {
	var ids []string
	for _, a := range r.s.Subagents {
		if a.EndedAt == nil {
			ids = append(ids, a.ID)
		}
	}

	return ids
}

func (r *rig) wantRunning(ids ...string) {
	r.t.Helper()
	if got := r.running(); !slices.Equal(got, ids) {
		r.t.Fatalf("running sub-agents = %v, want %v", got, ids)
	}
}

// done makes a plan of one item and finishes it.
func done(t *testing.T, r *rig) {
	t.Helper()
	mustSet(t, r, "g", "a")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"})
}

// The end of a handback may come after the SubagentStop, or without one.
func TestHandbackEndsTheSubagent(t *testing.T) {
	// general-purpose: the start of the call was lost, so nothing marks the end
	// of it as cut off.
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("SubagentHandback"), use("h1"))
	r.wantRunning()

	// web-fetch: neither SubagentStart nor SubagentStop.
	r = in(t, StateWorking)
	r.pre("WebFetch", "w1", agent("a1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("WebFetch"), use("w1"))
	r.pre("SubagentHandback", "h1", agent("a1"))
	_, changes := r.apply(hookproto.EventPostToolUse, agent("a1"), tool("SubagentHandback"), use("h1"))
	r.wantRunning()
	r.wantTools()
	r.want(StateWorking) // the turn goes on
	if !slices.Contains(kinds(changes), ChangeSubagentEnded) {
		t.Errorf("changes: %+v", changes)
	}

	// It never adds one.
	r = in(t, StateIdle)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("SubagentHandback"), use("h1"))
	r.want(StateIdle)
	if len(r.s.Subagents) != 0 {
		t.Errorf("added: %+v", r.s.Subagents)
	}

	// After the turn it leaves the session idle.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop)
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("SubagentHandback"), use("h1"))
	r.want(StateIdle)

	// A failed one is ordinary activity.
	r = in(t, StateWorking)
	r.apply(hookproto.EventPostToolUseFailure, agent("a1"), tool("SubagentHandback"), use("h1"))
	r.wantRunning("a1")

	// One older than what the agent did since says nothing.
	r = in(t, StateWorking)
	old := sentAt(r.client())
	r.pre("Bash", "t1", agent("a1"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("SubagentHandback"), use("h1"), old)
	r.wantRunning("a1")
}

func TestForegroundCallEndsTheSpawnedAgent(t *testing.T) {
	for name, caller := range map[string]opt{"main": func(*hookproto.Event) {}, "nested": agent("parent")} {
		r := in(t, StateWorking)
		r.apply(hookproto.EventSubagentStart, agent("parent"))
		r.apply(hookproto.EventSubagentStart, agent("child"))
		r.apply(hookproto.EventPostToolUse, caller, spawned("child", true), use("c1"))
		if !slices.Equal(r.running(), []string{"parent", "child"}) {
			t.Errorf("%s, background: %v", name, r.running())
		}
		r.apply(hookproto.EventPostToolUse, caller, spawned("child", false), use("c2"))
		if !slices.Equal(r.running(), []string{"parent"}) {
			t.Errorf("%s, foreground: %v", name, r.running())
		}
		r.apply(hookproto.EventPostToolUse, caller, spawned("nobody", false), use("c3"))
		if len(r.s.Subagents) != 2 {
			t.Errorf("%s: added %+v", name, r.s.Subagents)
		}
	}
	// The child did something after the call returned: it runs again.
	r := in(t, StateWorking)
	old := sentAt(r.client())
	r.pre("Bash", "t1", agent("child"))
	r.apply(hookproto.EventPostToolUse, spawned("child", false), use("c1"), old)
	r.wantRunning("child")
}

func TestStopListsTheBackgroundAgents(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	r.apply(hookproto.EventSubagentStart, agent("lost"))
	r.pre("Bash", "s1", agent("lost"))
	// The lost one is over, so nothing runs and the stop is blocked.
	reply, _ := r.apply(hookproto.EventStop, listed(0))
	r.wantRunning()
	r.wantTools()
	if reply.Block == "" || r.s.TurnDone {
		t.Fatalf("not blocked: %+v", r.s)
	}

	r = in(t, StateWorking)
	mustSet(t, r, "g", "a")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	// Two agents and a shell run; the second agent's start was missed.
	reply, changes := r.apply(hookproto.EventStop, listed(3, "a1", "a2"))
	r.want(StateWorking)
	r.wantRunning("a1", "a2")
	if reply.Block != "" || r.s.BackgroundTasks != 1 || !r.s.Subagents[0].Listed || !r.s.Subagents[1].Listed ||
		r.s.Subagents[1].Type != "" || !slices.Contains(kinds(changes), ChangeSubagentStarted) {
		t.Fatalf("%+v %+v", r.s, changes)
	}
	r.pre("Bash", "s2", agent("a2"))
	if r.s.Subagents[1].Type != "general-purpose" {
		t.Errorf("type not filled in: %+v", r.s.Subagents[1])
	}
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a2"))
	r.want(StateWorking) // the shell
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"})
	r.apply(hookproto.EventStop, listed(0))
	r.want(StateIdle)
}

// The listed agents are not counted a second time among the background tasks.
func TestListedAgentsAreNotCountedTwice(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop, listed(1, "a1"))
	if r.s.BackgroundTasks != 0 {
		t.Errorf("background tasks: %d", r.s.BackgroundTasks)
	}
}

func TestStopListAndOrder(t *testing.T) {
	// An agent that acted after the stop was sent is not ended by it.
	r := in(t, StateWorking)
	old := sentAt(r.client())
	r.pre("Bash", "s1", agent("a1"))
	r.apply(hookproto.EventStop, listed(0), old)
	r.wantRunning("a1")

	// One that ended after the stop was sent stays ended, and its report is
	// awaited.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	old = sentAt(r.client())
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventStop, listed(1, "a1"), old)
	r.wantRunning()
	r.want(StateWorking)
	if r.s.TurnDone {
		t.Error("done before the report")
	}
	r.apply(hookproto.EventUserPromptSubmit, report())
	r.apply(hookproto.EventStop, listed(0))
	r.want(StateIdle)
	if !Finished(r.s) {
		t.Error("not finished after the report")
	}

	// One that ended before is running again.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventStop, listed(1, "a1"))
	r.wantRunning("a1")
	r.want(StateWorking)

	// Later events revive an agent the list ended.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop, listed(0))
	r.want(StateIdle)
	r.pre("Bash", "s1", agent("a1"))
	r.wantRunning("a1")
	r.want(StateWorking)
}

func TestListedAgentMayBeSilentLonger(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.wait(20 * time.Minute)
	r.apply(hookproto.EventStop, listed(1, "a1"))
	r.wait(2*time.Hour - time.Second)
	r.sweep()
	r.want(StateWorking)
	r.wantRunning("a1")
	r.wait(time.Second)
	r.sweep()
	r.wantRunning()
	r.want(StateQuiet)
	if !r.s.LostWork || !Unconfirmed(r.s) {
		t.Errorf("lost work: %+v", r.s)
	}
}

func TestLostWork(t *testing.T) {
	lost := func(name string, start func(*rig)) {
		r := in(t, StateWorking)
		done(t, r)
		start(r)
		r.wait(15 * time.Minute)
		r.sweep()
		if r.s.State != StateWorking || Unconfirmed(r.s) {
			t.Errorf("%s at 15 min: %s %v", name, r.s.State, r.s.LostWork)
		}
		r.wait(2 * time.Hour)
		changes := r.sweep()
		if r.s.State != StateQuiet || !r.s.LostWork || !Unconfirmed(r.s) || Finished(r.s) ||
			!slices.Contains(kinds(changes), ChangeState) || r.s.BackgroundTasks != 0 || r.s.running() || len(r.s.Tools) != 0 {
			t.Errorf("%s at 2 h: %+v", name, r.s)
		}
		// Any new state clears it.
		r.apply(hookproto.EventPostToolUse, tool("Bash"))
		if r.s.State != StateWorking || r.s.LostWork {
			t.Errorf("%s after activity: %s %v", name, r.s.State, r.s.LostWork)
		}
	}
	lost("tool", func(r *rig) { r.pre("Bash", "t1") })
	lost("background", func(r *rig) { r.apply(hookproto.EventStop, background(1)) })
	// Its turn is over.
	lost("listed agent", func(r *rig) {
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.apply(hookproto.EventStop, listed(1, "a1"))
	})

	// A listed agent lost before another one is still remembered.
	r := in(t, StateWorking)
	r.apply(hookproto.EventStop, listed(2, "a1", "a2"))
	r.wait(time.Minute)
	r.apply(hookproto.EventPostToolUse, agent("a2"), tool("Read"))
	r.wait(2*time.Hour - time.Minute)
	r.sweep()
	r.wantRunning("a2")
	r.wait(2 * time.Minute)
	r.sweep()
	r.want(StateQuiet)
	if !r.s.LostWork {
		t.Error("forgot the first agent")
	}

	// A tool dropped for its age while events keep coming is not lost work.
	r = in(t, StateWorking)
	r.pre("Bash", "t1")
	for range 13 {
		r.wait(10 * time.Minute)
		r.apply(hookproto.EventNotification, notification("idle_prompt"))
		r.sweep()
	}
	r.wantTools()
	r.wait(5 * time.Minute)
	r.sweep()
	r.wait(10 * time.Minute)
	r.sweep()
	r.want(StateQuiet)
	if r.s.LostWork {
		t.Error("an old tool is not lost work")
	}

	// Nothing known to run: quiet, nothing lost.
	r = in(t, StateWorking)
	r.wait(15 * time.Minute)
	r.sweep()
	r.want(StateQuiet)
	if r.s.LostWork {
		t.Error("nothing was lost")
	}

	// An ended session has nothing to confirm.
	r = in(t, StateWorking)
	r.pre("Bash", "t1")
	r.wait(2 * time.Hour)
	r.sweep()
	r.wait(idleEnd)
	r.sweep()
	r.want(StateEnded)
	if r.s.LostWork {
		t.Error("lost work on an ended session")
	}
}

func TestReportDuringATurn(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	if reply, _ := r.apply(hookproto.EventStop); reply.Block == "" {
		t.Fatal("not blocked")
	}
	r.pre("Bash", "t1")
	r.apply(hookproto.EventPermissionRequest, tool("Write"))
	turnEnd := r.s.TurnEndClientAt
	r.apply(hookproto.EventUserPromptSubmit, report(), prompt("p2"))
	r.want(StateWaiting)
	r.wantTools("t1")
	if !r.s.BlockedThisTurn || !r.s.TurnEndClientAt.Equal(turnEnd) || r.s.TurnEnded || r.s.PromptID != "" {
		t.Errorf("a new turn: %+v", r.s)
	}
}

func TestReportAfterATurn(t *testing.T) {
	r := in(t, StateWorking)
	done(t, r)
	r.apply(hookproto.EventUserPromptExpansion, command("review", "p1"))
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventPermissionRequest, tool("Write"))
	r.apply(hookproto.EventStop, listed(1, "a1"))
	r.s.Reminded, r.s.BlockedThisTurn = true, true
	r.s.Plan.Rearmed = false
	reply, _ := r.apply(hookproto.EventUserPromptSubmit, report(), prompt("p9"))
	r.want(StateWorking)
	r.wantRunning("a1")
	if reply.Context != "" || r.s.Plan.Rearmed || !r.s.Reminded || r.s.Command != "review" ||
		r.s.TurnEnded || r.s.BlockedThisTurn || r.s.TurnDone || len(r.s.Waits) != 0 {
		t.Errorf("%+v %+v %q", r.s, r.s.Plan, reply.Context)
	}
}

func TestCommand(t *testing.T) {
	want := func(t *testing.T, r *rig, command string) {
		t.Helper()
		if r.s.Command != command {
			t.Errorf("command %q, want %q", r.s.Command, command)
		}
	}
	// Before its prompt, as recorded for /code-review.
	r := in(t, StateIdle)
	sent := sentAt(r.client())
	r.apply(hookproto.EventUserPromptExpansion, command("review", "p1"))
	r.want(StateIdle)
	// The prompt's hook started earlier than the expansion's: it must still
	// start the turn.
	r.apply(hookproto.EventUserPromptSubmit, prompt("p1"), sent)
	r.want(StateWorking)
	want(t, r, "review")
	// The next prompt clears it, a report does not.
	r.apply(hookproto.EventUserPromptSubmit, report(), prompt("p2"))
	want(t, r, "review")
	r.apply(hookproto.EventUserPromptSubmit, prompt("p3"))
	want(t, r, "")

	// After its prompt, older than what came since.
	r = in(t, StateIdle)
	sent = sentAt(r.client())
	r.apply(hookproto.EventUserPromptSubmit, prompt("p1"))
	r.apply(hookproto.EventStop)
	r.apply(hookproto.EventUserPromptExpansion, command("review", "p1"), sent)
	want(t, r, "review")
	r.want(StateIdle)

	// A late expansion of an earlier prompt, or without an ID, is ignored.
	r.apply(hookproto.EventUserPromptSubmit, prompt("p2"))
	r.apply(hookproto.EventStop)
	r.apply(hookproto.EventUserPromptExpansion, command("other", "p1"), sent)
	r.apply(hookproto.EventUserPromptExpansion, command("other", ""), sent)
	want(t, r, "")

	// Without IDs a prompt always clears.
	r.apply(hookproto.EventUserPromptExpansion, command("review", ""))
	want(t, r, "review")
	r.apply(hookproto.EventUserPromptSubmit)
	want(t, r, "")

	// It reopens an ended session like any event.
	r = in(t, StateEnded)
	r.apply(hookproto.EventUserPromptExpansion, command("review", "p1"))
	r.want(StateIdle)
}

func TestPlanMode(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventPreToolUse, mode("plan"), tool("Read"))
	sent := sentAt(r.client().Add(-time.Second))
	for name, opts := range map[string][]opt{
		"no mode": nil, "sub-agent": {mode("default"), agent("a1")}, "stale": {mode("default"), sent},
	} {
		r.apply(hookproto.EventPostToolUse, opts...)
		if !r.s.PlanMode {
			t.Fatalf("%s left plan mode", name)
		}
	}
	r.apply(hookproto.EventPostToolUse, mode("acceptEdits"))
	if r.s.PlanMode {
		t.Error("still in plan mode")
	}
}

func TestFinished(t *testing.T) {
	finish := func() *rig {
		r := in(t, StateWorking)
		done(t, r)

		return r
	}
	r := finish()
	if Finished(r.s) {
		t.Error("finished during the turn")
	}
	_, changes := r.apply(hookproto.EventStop)
	if !Finished(r.s) || changes[len(changes)-1].Data["finished"] != "true" {
		t.Fatalf("after the stop: %v %+v", r.s.TurnDone, changes)
	}
	r.apply(hookproto.EventSessionStart, source("compact"))
	r.apply(hookproto.EventPostToolUse, agent("a1"), tool("Read"))
	if !r.s.TurnDone {
		t.Error("cleared by compaction or a sub-agent")
	}
	for name, c := range map[string]struct {
		event string
		opts  []opt
	}{
		"prompt":       {hookproto.EventUserPromptSubmit, nil},
		"report":       {hookproto.EventUserPromptSubmit, []opt{report()}},
		"tool start":   {hookproto.EventPreToolUse, []opt{tool("Bash")}},
		"tool end":     {hookproto.EventPostToolUse, []opt{tool("Bash")}},
		"tool failure": {hookproto.EventPostToolUseFailure, []opt{tool("Bash")}},
		"denied":       {hookproto.EventPermissionDenied, []opt{tool("Bash")}},
		"question":     {hookproto.EventPermissionRequest, []opt{tool("Bash")}},
		"interrupt":    {hookproto.EventInterrupt, nil},
		"stop failure": {hookproto.EventStopFailure, nil},
		"resume":       {hookproto.EventSessionStart, []opt{source("resume")}},
	} {
		r := finish()
		r.apply(hookproto.EventStop)
		r.apply(c.event, c.opts...)
		if r.s.TurnDone || Finished(r.s) {
			t.Errorf("%s did not clear it", name)
		}
	}

	// Open items, or work still running, are not finished.
	r = in(t, StateWorking)
	mustSet(t, r, "g", "a")
	_, changes = r.apply(hookproto.EventStop)
	if Finished(r.s) || changes[len(changes)-1].Data["finished"] != "" {
		t.Errorf("open item: %+v", changes)
	}
	r = finish()
	r.apply(hookproto.EventStop, background(1))
	if Finished(r.s) {
		t.Error("finished with a background task")
	}

	// Silence alone never finishes.
	r = finish()
	r.wait(3 * time.Hour)
	r.sweep()
	if Finished(r.s) {
		t.Error("finished by a timeout")
	}
}

func TestNote(t *testing.T) {
	finished := func() *rig {
		r := in(t, StateWorking)
		done(t, r)
		r.apply(hookproto.EventStop)

		return r
	}
	r := finished()
	reply, changes := r.apply(hookproto.EventUserPromptSubmit)
	if reply.Context != NoteText || !r.s.Reminded || !r.s.Plan.Rearmed || !slices.Contains(kinds(changes), ChangeReminded) {
		t.Fatalf("%q %+v %+v", reply.Context, r.s.Plan, changes)
	}
	// Once per finished plan, and no reminder on top of it.
	for range reminderAfter + 1 {
		if reply, _ := r.apply(hookproto.EventPostToolUse, tool("Bash")); reply.Context != "" {
			t.Fatalf("reminded again: %q", reply.Context)
		}
	}
	if reply, _ := r.apply(hookproto.EventUserPromptSubmit); reply.Context != "" {
		t.Errorf("told twice: %q", reply.Context)
	}

	// In plan mode too.
	r = finished()
	reply, changes = r.apply(hookproto.EventUserPromptSubmit, mode("plan"))
	if reply.Context != NoteText || !r.s.Reminded || !slices.Contains(kinds(changes), ChangeReminded) {
		t.Fatalf("plan mode: %q %+v", reply.Context, r.s)
	}

	// Not for an open plan.
	r = in(t, StateWorking)
	mustSet(t, r, "g", "a")
	if reply, _ := r.apply(hookproto.EventUserPromptSubmit); reply.Context != "" {
		t.Errorf("open plan: %q", reply.Context)
	}
}

func TestItemKind(t *testing.T) {
	r := in(t, StateWorking)
	set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{{Text: "a", Kind: "code"}, {Text: "b", Kind: "nonsense"}}})
	kind := func(want ...ItemKind) {
		t.Helper()
		var got []ItemKind
		for _, it := range r.s.Plan.Items {
			got = append(got, it.Kind)
		}
		if !slices.Equal(got, want) {
			t.Errorf("kinds %q, want %q", got, want)
		}
	}
	kind("code", "")
	set(t, r, SetPlanInput{Goal: "g", Items: []SetItem{{ID: "p1.1", Text: "a"}, {ID: "p1.2", Text: "b", Kind: "docs"}}})
	kind("code", "docs")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Kind: "review"}, ItemUpdate{ID: "p1.2", Kind: "nonsense"})
	kind("review", "docs")
	if _, err := UpdatePlan(r.s, UpdatePlanInput{Add: []AddItem{
		{Text: "c", Kind: "research"}, {Text: "d", Kind: "design"}, {Text: "e", Kind: "test"}, {Text: "f", Kind: "release"},
	}}, r.wait(time.Second).now); err != nil {
		t.Fatal(err)
	}
	kind("review", "docs", "research", "design", "test", "release")
}

func TestUpdateGoal(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a")
	update := func(in UpdatePlanInput) (PlanResult, error) { return UpdatePlan(r.s, in, r.wait(time.Second).now) }
	goal := func(v string) *string { return &v }

	res, err := update(UpdatePlanInput{Goal: goal(" New\ngoal ")})
	if err != nil {
		t.Fatal(err)
	}
	if r.s.Plan.Goal != "New goal" || r.s.Plan.Revision != 2 || res.Text != "0/1 done" ||
		len(res.Changes) != 1 || res.Changes[0].Kind != ChangePlanRevised ||
		res.Changes[0].Data["plan"] != "p1" || res.Changes[0].Data["goal"] != "New goal" {
		t.Errorf("%+v %+v", r.s.Plan, res)
	}
	if res, err = update(UpdatePlanInput{Goal: goal("New goal")}); err != nil || r.s.Plan.Revision != 2 || len(res.Changes) != 0 {
		t.Errorf("same goal: %v %+v", err, res)
	}
	var input InputError
	for name, v := range map[string]string{"empty": " ", "long": strings.Repeat("x", MaxGoal+1)} {
		if _, err := update(UpdatePlanInput{Goal: goal(v)}); !errors.As(err, &input) {
			t.Errorf("%s: %v", name, err)
		}
	}

	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "done"})
	_, err = update(UpdatePlanInput{Goal: goal("Next"), Add: []AddItem{{Text: "b"}}})
	if !errors.As(err, &input) || !strings.Contains(err.Error(), "plan_set") ||
		r.s.Plan.Goal != "New goal" || len(r.s.Plan.Items) != 1 {
		t.Errorf("finished plan: %v %+v", err, r.s.Plan)
	}
}

func TestBadgeLeftInProgress(t *testing.T) {
	r := in(t, StateWorking)
	mustSet(t, r, "g", "a")
	mustUpdate(t, r, ItemUpdate{ID: "p1.1", Status: "in_progress"})
	r.wait(time.Hour)
	wantBadges(t, r)
	r.apply(hookproto.EventInterrupt)
	wantBadges(t, r, BadgeLeftInProgress)
	r.apply(hookproto.EventUserPromptSubmit)
	r.wait(15 * time.Minute)
	r.sweep()
	wantBadges(t, r, BadgeLeftInProgress)
	r.apply(hookproto.EventSessionEnd)
	wantBadges(t, r)
}

func TestNoPlanBadgeNeedsAPromptToPlanFor(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventPostToolUse, mode("plan"))
	wantBadges(t, r)
	r.apply(hookproto.EventPostToolUse, mode("default"))
	wantBadges(t, r, BadgeNoPlan)
	r.apply(hookproto.EventUserPromptExpansion, command("review", "p1"))
	wantBadges(t, r)
}

// A 0.1.x client sends none of the new fields.
func TestOlderClient(t *testing.T) {
	// A background report looks like a prompt, so the plan is over at once.
	r := in(t, StateWorking)
	done(t, r)
	r.apply(hookproto.EventStop, background(1))
	r.apply(hookproto.EventUserPromptSubmit)
	if !r.s.Plan.Rearmed {
		t.Error("not taken for a prompt")
	}

	// A background agent whose end got lost stays for 30 minutes.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop)
	r.wait(SubagentTimeout - 2*time.Second) // since its start
	r.sweep()
	r.wantRunning("a1")
	r.wait(time.Second)
	r.sweep()
	r.wantRunning()
}

// The end of work that a timeout gave up was not seen, so nothing is finished.
func TestTimeoutsNeverFinish(t *testing.T) {
	after := func(start func(*rig)) *rig {
		r := in(t, StateWorking)
		done(t, r)
		start(r)

		return r
	}
	// An unlisted agent at 30 min after the turn.
	r := after(func(r *rig) {
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.apply(hookproto.EventStop)
	})
	r.wait(SubagentTimeout)
	changes := r.sweep()
	r.want(StateIdle)
	if Finished(r.s) || changes[len(changes)-1].Data["finished"] != "" {
		t.Errorf("unlisted agent: %+v", changes)
	}

	// A listed one at 2 h, while other events keep coming.
	r = after(func(r *rig) {
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.apply(hookproto.EventStop, listed(1, "a1"))
	})
	for range 12 {
		r.wait(10 * time.Minute)
		r.apply(hookproto.EventNotification, notification("idle_prompt"))
		r.sweep()
	}
	r.wantRunning()
	r.want(StateIdle)
	if Finished(r.s) {
		t.Error("listed agent")
	}

	// A tool dropped while another sub-agent runs, which ends normally later.
	r = after(func(r *rig) {
		r.apply(hookproto.EventSubagentStart, agent("a1"))
		r.apply(hookproto.EventSubagentStart, agent("a2"))
		r.pre("Bash", "s1", agent("a1"))
		r.apply(hookproto.EventStop)
	})
	for range 11 {
		r.wait(11 * time.Minute)
		r.apply(hookproto.EventPostToolUse, agent("a2"), tool("Read"))
		r.sweep()
	}
	r.wantTools()
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a2"))
	r.want(StateIdle)
	if Finished(r.s) {
		t.Error("dropped tool")
	}

	// Background tasks.
	r = after(func(r *rig) { r.apply(hookproto.EventStop, background(1)) })
	r.wait(LongRunningLimit)
	r.sweep()
	if r.s.TurnDone {
		t.Error("background task")
	}
}

// As recorded: a foreground agent of a background agent is not listed by a stop,
// though it is working.
func TestStopKeepsNestedForegroundAgents(t *testing.T) {
	r := in(t, StateWorking)
	done(t, r)
	r.apply(hookproto.EventSubagentStart, agent("parent"))
	r.apply(hookproto.EventPostToolUse, tool("Agent"), spawned("parent", true), use("c1"))
	r.pre("Agent", "c2", agent("parent"))
	r.apply(hookproto.EventSubagentStart, agent("child"))
	r.pre("Bash", "b1", agent("child"))
	r.apply(hookproto.EventStop, listed(1, "parent"))
	r.wantRunning("parent", "child")
	r.wantTools("c2", "b1")
	if r.s.Subagents[1].Listed {
		t.Error("the child is not listed")
	}
	r.apply(hookproto.EventPostToolUse, agent("child"), tool("Bash"), use("b1"))
	r.apply(hookproto.EventSubagentStop, agent("child"))
	r.apply(hookproto.EventPostToolUse, agent("parent"), spawned("child", false), use("c2"))
	r.apply(hookproto.EventSubagentStop, agent("parent"))
	r.wantRunning()
	r.apply(hookproto.EventUserPromptSubmit, report())
	r.apply(hookproto.EventStop, listed(0))
	r.want(StateIdle)

	// Two levels deep, with an open question, beside a lost agent.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("ghost"))
	r.apply(hookproto.EventSubagentStart, agent("parent"))
	r.wait(time.Minute)
	r.pre("Agent", "c1", agent("parent"))
	r.apply(hookproto.EventSubagentStart, agent("child"))
	r.pre("Task", "c2", agent("child"))
	r.apply(hookproto.EventSubagentStart, agent("grandchild"))
	r.ask("Bash", agent("grandchild"))
	r.apply(hookproto.EventStop, listed(1, "parent"))
	r.wantRunning("parent", "child", "grandchild")
	r.want(StateWaiting)
	// The parent's call returns: the child is over by it.
	r.apply(hookproto.EventPostToolUse, agent("parent"), spawned("child", false), use("c1"))
	r.wantRunning("parent", "grandchild")

	// Nothing keeps the child of an agent that is over.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("parent"))
	r.pre("Agent", "c1", agent("parent"))
	r.apply(hookproto.EventSubagentStart, agent("child"))
	r.apply(hookproto.EventStop, listed(0))
	r.wantRunning()
}

// A listed agent that ends after the turn is followed by its report: until that
// turn is over, nothing is finished.
func TestListedAgentsReportIsAwaited(t *testing.T) {
	ends := map[string]func(r *rig, id string) []Change{
		"stop": func(r *rig, id string) []Change {
			_, c := r.apply(hookproto.EventSubagentStop, agent(id))

			return c
		},
		"stop then handback": func(r *rig, id string) []Change {
			_, a := r.apply(hookproto.EventSubagentStop, agent(id))
			_, b := r.apply(hookproto.EventPostToolUse, agent(id), tool("SubagentHandback"), use("h"+id))

			return append(a, b...)
		},
		"handback": func(r *rig, id string) []Change {
			_, c := r.apply(hookproto.EventPostToolUse, agent(id), tool("SubagentHandback"), use("h"+id))

			return c
		},
		"spawned": func(r *rig, id string) []Change {
			_, c := r.apply(hookproto.EventPostToolUse, agent("other"), spawned(id, false), use("c"+id))

			return c
		},
	}
	idle := func(changes []Change) []string {
		var out []string
		for _, c := range changes {
			if c.Kind == ChangeState && c.Data["to"] == string(StateIdle) {
				out = append(out, c.Data["finished"])
			}
		}

		return out
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			start := func(ids ...string) *rig {
				r := in(t, StateWorking)
				done(t, r)
				for _, id := range ids {
					r.apply(hookproto.EventSubagentStart, agent(id))
				}
				r.apply(hookproto.EventStop, listed(len(ids), ids...))

				return r
			}
			r := start("a1", "a2")
			if name == "spawned" { // the caller is one of them
				r = start("a1", "a2", "other")
			}
			changes := end(r, "a1")
			changes = append(changes, end(r, "a2")...)
			if name == "spawned" {
				changes = append(changes, end(r, "other")...)
			}
			r.wantRunning()
			r.want(StateWorking)
			_, c := r.apply(hookproto.EventUserPromptSubmit, report())
			changes = append(changes, c...)
			_, c = r.apply(hookproto.EventStop, listed(0))
			changes = append(changes, c...)
			if got := idle(changes); !slices.Equal(got, []string{"true"}) {
				t.Errorf("entries to idle: %q", got)
			}

			// The report is lost.
			r = start("a1")
			if name == "spawned" {
				r = start("a1", "other")
			}
			end(r, "a1")
			if name == "spawned" {
				r.apply(hookproto.EventSubagentStop, agent("other"))
			}
			r.wait(UnconfirmedAfter)
			r.sweep()
			r.want(StateQuiet)
			if Unconfirmed(r.s) || Finished(r.s) {
				t.Errorf("lost report: %+v", r.s)
			}
		})
	}

	// A second end of an agent whose report has been handled says nothing.
	r := in(t, StateWorking)
	done(t, r)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop, listed(1, "a1"))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.apply(hookproto.EventUserPromptSubmit, report())
	r.apply(hookproto.EventStop, listed(0))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	if !Finished(r.s) {
		t.Errorf("taken back: %+v", r.s)
	}

	// Its open question closing must not make the session idle either.
	r = in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.apply(hookproto.EventStop, listed(1, "a1"))
	r.ask("Bash", agent("a1"))
	r.apply(hookproto.EventSubagentStop, agent("a1"))
	r.want(StateWorking)
}

// Once a session has ended, nothing brings "finished" back.
func TestEndTakesFinishedBack(t *testing.T) {
	ends := map[string]func(r *rig){
		"idle end":   func(r *rig) { r.wait(idleEnd).sweep() },
		"End":        func(r *rig) { End(r.s, r.now) },
		"SessionEnd": func(r *rig) { r.apply(hookproto.EventSessionEnd) },
	}
	reopen := map[string]func(r *rig){
		"expansion":    func(r *rig) { r.apply(hookproto.EventUserPromptExpansion, command("review", "p1")) },
		"notification": func(r *rig) { r.apply(hookproto.EventNotification, notification("idle_prompt")) },
	}
	for name, end := range ends {
		for by, again := range reopen {
			r := in(t, StateWorking)
			done(t, r)
			r.apply(hookproto.EventStop)
			end(r)
			r.want(StateEnded)
			if r.s.TurnDone {
				t.Errorf("%s: still done", name)
			}
			// As stored before this rule.
			r.s.TurnDone = true
			again(r)
			r.want(StateIdle)
			if Finished(r.s) {
				t.Errorf("%s, %s: finished again", name, by)
			}
		}
	}
}
