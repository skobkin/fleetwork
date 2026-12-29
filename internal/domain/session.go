// Package domain holds the rules for sessions and plans. It does no I/O and
// takes the time as an argument; every time it compares against is the
// server's, except that client times order the events of one session.
package domain

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"fleetwork/internal/hookproto"
)

// State is what a session is doing.
type State string

// Session states.
const (
	StateWorking State = "working"
	StateWaiting State = "waiting"
	StateIdle    State = "idle"
	StateQuiet   State = "quiet"
	StateEnded   State = "ended"
)

// Timeouts, measured with the server's clock from the last event received.
const (
	UnconfirmedAfter   = 15 * time.Minute // a working session without a signal
	LongRunningLimit   = 2 * time.Hour    // a tool or background task in flight
	SubagentTimeout    = 30 * time.Minute // LongRunningLimit for a listed one
	UnpinAfter         = 4 * time.Hour
	WaitingEndAfter    = 24 * time.Hour
	clockJumpTolerance = 5 * time.Minute
	declinedAfter      = 3 * time.Second // between a question and a later call
	asyncStartSlack    = 2 * time.Second // starts are sent in the background
)

// Bounds on what one session keeps.
const (
	MaxTools         = 100
	MaxFinishedTools = 64
	MaxSubagents     = 200
	MaxWaits         = 16
	reminderAfter    = 8
	maxFieldRunes    = 256
)

// Kinds of timeline changes.
const (
	ChangeSessionStarted  = "session_started" // data: source
	ChangeState           = "state"           // data: from, to and finished
	ChangeSubagentStarted = "subagent_started"
	ChangeSubagentEnded   = "subagent_ended"
	ChangePlanCreated     = "plan_created" // data: plan, goal
	ChangePlanRevised     = "plan_revised" // data: plan and reason, or plan and goal
	ChangeItem            = "item"         // data: id, status
	ChangeItemAdded       = "item_added"   // data: id
	ChangeReminded        = "reminded"
	ChangeStopBlocked     = "stop_blocked" // data: ids
)

// Change is one entry for the timeline.
type Change struct {
	Kind string
	Data map[string]string
	At   time.Time
}

// ToolInFlight is a tool call that has started and not yet finished.
type ToolInFlight struct {
	ID        string
	AgentID   string // empty for the main agent
	Name      string
	StartedAt time.Time // server receive time
	ClientAt  time.Time // client time of the start
}

// Subagent is a sub-agent of a session.
type Subagent struct {
	ID            string
	Type          string
	StartedAt     time.Time
	LastEventAt   time.Time
	EndedAt       *time.Time
	EndedClientAt time.Time // client time of its SubagentStop
	LastClientAt  time.Time // newest client time of its own events
	// Listed means a stop named it as running in the background: its end will
	// be reported, so it may be silent for longer.
	Listed bool
}

// Session is one agent session on one machine.
type Session struct {
	ID               int64
	MachineID        int64
	Harness          string
	HarnessSessionID string

	CWD, Project, Branch, Model string

	State      State
	StateSince time.Time
	StartedAt  time.Time
	// LastClientAt is the newest client time of any agent and only detects a
	// clock that jumped. Events are ordered per agent: by MainClientAt and
	// Subagent.LastClientAt.
	LastClientAt time.Time
	MainClientAt time.Time
	LastEventAt  time.Time
	LastChangeAt time.Time
	EndedAt      *time.Time

	Tools         []ToolInFlight
	FinishedTools []string // the newest tool IDs that finished or were closed
	// TurnEndClientAt is the client time of the last event that ended a turn.
	// Tool starts older than it arrived too late to matter.
	TurnEndClientAt time.Time
	TurnEnded       bool
	// BeganClientAt is the client time of the last prompt or session start. A
	// session end older than it arrived too late to matter.
	BeganClientAt time.Time
	Waits         []Wait // open questions; the session waits while there are any

	ToolCalls       int // finished main-agent calls
	CallsSincePlan  int
	BackgroundTasks int
	Reminded        bool
	BlockedThisTurn bool

	PromptID      string // of the last real prompt
	Command       string // the slash command being worked on
	CommandPrompt string // the prompt the command came with
	PlanMode      bool
	TurnDone      bool // the last stop went through and nothing started since
	LostWork      bool // quiet because work known to run was given up

	Subagents []Subagent
	Plan      *Plan   // the current plan
	Archived  []*Plan // plans replaced since loading, for storage to save
}

// ApplyEvent updates the session with a hook event received at now. A session
// with a zero StartedAt is registered by it.
func ApplyEvent(s *Session, e hookproto.Event, now time.Time) (hookproto.Reply, []Change) {
	t := begin(s, now)
	if t.created {
		s.StartedAt, s.State, s.StateSince = now, StateIdle, now
		s.CWD, s.Project, s.Branch, s.Model = e.CWD, clip(e.Project), clip(e.Branch), clip(e.Model)
		if s.Project == "" { // Git did not answer the client in time
			s.Project = clip(path.Base(e.CWD))
		}
	}
	stale := order(s, e)
	s.LastEventAt = now
	main := e.AgentID == ""
	if main && !stale && e.PermissionMode != "" {
		s.PlanMode = e.PermissionMode == "plan"
	}
	// Compaction starts a session again inside a running one: only activity.
	began := e.Event == hookproto.EventUserPromptSubmit ||
		e.Event == hookproto.EventSessionStart && e.Source != "compact"
	if main && began && e.At.After(s.BeganClientAt) {
		s.BeganClientAt = e.At
	}

	var reply hookproto.Reply
	ignored := false
	switch e.Event {
	case hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure:
		// A finished call is a fact whatever order it arrives in.
		if main {
			s.ToolCalls++
			s.CallsSincePlan++
		}
		ignored = s.wasCutOff(e)
		s.finishTool(e.ToolUseID)
		s.answer(e)
	case hookproto.EventPermissionDenied:
		ignored = s.wasCutOff(e)
		s.finishTool(e.ToolUseID)
		s.answer(e)
	case hookproto.EventPreToolUse:
		ignored = s.startIsObsolete(e)
		if ignored {
			// The call may still report its end.
			s.finishTool(e.ToolUseID)
		}
		s.moveOn(e)
	case hookproto.EventUserPromptExpansion:
		// Its hook runs beside the prompt's, so it may arrive after the prompt
		// it belongs to and look stale.
		if main && e.Command != "" && (!stale || e.PromptID != "" && e.PromptID == s.PromptID) {
			s.Command, s.CommandPrompt = e.Command, e.PromptID
		}
	case hookproto.EventUserPromptSubmit, hookproto.EventStop, hookproto.EventStopFailure, hookproto.EventInterrupt,
		hookproto.EventSessionEnd:
		// A report that arrives during a turn ends nothing.
		during := e.Event == hookproto.EventUserPromptSubmit && e.Report && !s.TurnEnded
		if main && !during && e.At.After(s.TurnEndClientAt) {
			s.TurnEndClientAt = e.At
		}
	}

	// Tool reports sent after a session's end may arrive before it, so the end
	// counts unless the session has been in use again since.
	ends := main && e.Event == hookproto.EventSessionEnd && !e.At.Before(s.BeganClientAt)
	switch {
	case ignored:
	case stale && !ends:
		t.applyStale(e)
	default:
		reply.Block = t.apply(e)
	}
	t.endSpawned(e)
	// A question overtaken by another event is still open, unless its turn is over.
	late := stale && (e.Event == hookproto.EventNotification || main && e.At.Before(s.TurnEndClientAt) || s.subagentOver(e))
	if asks(e) && !ignored && !late && s.State != StateEnded && s.addWait(e) {
		s.StateSince = now
	}
	t.resolve()
	// An expansion changes nothing, so it must not make its prompt look stale.
	if !stale && e.Event != hookproto.EventUserPromptExpansion {
		s.noteClientTime(e)
	}
	// Tool starts are sent in the background, so a late one still counts.
	if e.Event == hookproto.EventPreToolUse && !ignored && s.State != StateEnded {
		s.startTool(e, now)
	}

	switch {
	case e.Event == hookproto.EventSessionStart && main:
		reply.Context = startContext(s, e.Source)
	case e.Event == hookproto.EventSubagentStart:
		reply.Context = SubagentText
	case t.note:
		reply.Context = NoteText
	case !ignored && t.remind(e):
		reply.Context = ReminderText
	}

	return reply, t.commit(e.Source)
}

// longAgo is before every client time, but not zero, which means never.
var longAgo = time.Unix(0, 1).UTC()

// order reports whether an event is older than one of the same agent that has
// already been applied. Hooks of different agents run as separate processes, so
// their arrival order says nothing about each other.
func order(s *Session, e hookproto.Event) (stale bool) {
	at := e.At
	if at.IsZero() {
		return false
	}
	if s.LastClientAt.Sub(at) > clockJumpTolerance && !s.LastClientAt.IsZero() {
		// The client's clock jumped back: forget times from the old clock.
		s.LastClientAt, s.TurnEndClientAt, s.BeganClientAt = time.Time{}, time.Time{}, time.Time{}
		if !s.MainClientAt.IsZero() {
			s.MainClientAt = longAgo // it has still been heard: see begin
		}
		// Open questions and calls count from now on the new clock, so that a
		// later call still shows that a question was declined.
		for i := range s.Waits {
			s.Waits[i].At = at
		}
		for i := range s.Tools {
			s.Tools[i].ClientAt = at
		}
		for i := range s.Subagents {
			s.Subagents[i].LastClientAt, s.Subagents[i].EndedClientAt = time.Time{}, time.Time{}
		}
	}
	if at.After(s.LastClientAt) {
		s.LastClientAt = at
	}
	// Nothing sent before the session ended reopens it.
	if s.State == StateEnded && at.Before(s.TurnEndClientAt) {
		return true
	}
	if e.AgentID == "" {
		return at.Before(s.MainClientAt)
	}
	a := s.subagent(e.AgentID)

	return a != nil && (at.Before(a.LastClientAt) || a.EndedAt != nil && at.Before(a.EndedClientAt))
}

// noteClientTime remembers how far an agent's events have been applied.
func (s *Session) noteClientTime(e hookproto.Event) {
	if e.AgentID == "" {
		if !e.At.IsZero() {
			s.MainClientAt = e.At
		}
	} else if a := s.subagent(e.AgentID); a != nil && !e.At.IsZero() {
		a.LastClientAt = e.At
	}
}

// transition collects the changes of one operation and reports the state
// change from its net effect.
type transition struct {
	s       *Session
	now     time.Time
	created bool
	unheard bool // no event of the main agent has been applied yet
	from    State
	since   time.Time
	ended   *time.Time
	changes []Change
	note    bool // the prompt gets NoteText
	awaited bool // a background agent ended, and its report is still to come
}

func begin(s *Session, now time.Time) *transition {
	return &transition{
		s: s, now: now, created: s.StartedAt.IsZero(), unheard: s.MainClientAt.IsZero(),
		from: s.State, since: s.StateSince, ended: s.EndedAt,
	}
}

func (t *transition) add(kind string, data map[string]string) {
	t.changes = append(t.changes, Change{Kind: kind, Data: data, At: t.now})
}

func (t *transition) commit(source string) []Change {
	s := t.s
	if s.State != StateQuiet {
		s.LostWork = false
	}
	if s.State == StateEnded {
		s.TurnDone = false
	}
	switch {
	case t.created:
		started := Change{Kind: ChangeSessionStarted, Data: map[string]string{"source": clip(source)}, At: t.now}
		t.changes = slices.Insert(t.changes, 0, started)
		s.LastChangeAt, s.StateSince = t.now, t.now
	case s.State != t.from:
		data := map[string]string{"from": string(t.from), "to": string(s.State)}
		if Finished(s) {
			data["finished"] = "true"
		}
		t.add(ChangeState, data)
		s.LastChangeAt, s.StateSince = t.now, t.now
	}
	switch {
	case s.State != StateEnded:
		s.EndedAt = nil
	case t.from == StateEnded && !t.created:
		s.EndedAt = t.ended
	default:
		at := t.now
		s.EndedAt = &at
	}

	return t.changes
}

// apply handles an event that is newer than everything seen before, or a late
// session end that still counts, and returns the reason when a stop is blocked.
func (t *transition) apply(e hookproto.Event) (block string) {
	s := t.s
	main := e.AgentID == ""
	// An unknown SubagentStop (compaction sends one) is only activity. One after
	// the end of the session is part of its closing.
	if e.Event == hookproto.EventSubagentStop && (s.State == StateEnded || s.subagent(e.AgentID) == nil) {
		return ""
	}
	// Any other new event reopens an ended session. The late end of a call that
	// SessionEnd closed does not get here: see wasCutOff.
	if s.State == StateEnded {
		s.State, s.TurnDone = StateIdle, false
	}
	// A late session end knows less than what has been applied since.
	if main && (e.At.IsZero() || !e.At.Before(s.MainClientAt)) {
		s.identify(e, t.unheard)
	}

	switch e.Event {
	case hookproto.EventSessionStart:
		if main && e.Source != "compact" {
			t.endSubagents(e.At)
			s.Tools, s.Waits, s.BackgroundTasks, s.BlockedThisTurn, s.TurnEnded = nil, nil, 0, false, true
			s.State, s.TurnDone = StateIdle, false
		}
	case hookproto.EventUserPromptSubmit:
		switch {
		case !main:
		case e.Report:
			t.report()
		default:
			t.prompt(e)
		}
	case hookproto.EventPreToolUse, hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure,
		hookproto.EventPermissionDenied:
		// Any tool event shows the agent got its answer to an unnamed question.
		s.answerUnnamed(e.AgentID)
		if handsBack(e) {
			t.finishSubagent(e.AgentID, e.At)
		} else {
			t.active(e)
		}
	case hookproto.EventPermissionRequest:
		if main {
			s.TurnDone = false
		}
		t.touchSubagent(e, true)
	case hookproto.EventSubagentStart:
		if !main {
			t.touchSubagent(e, true)
			s.State = StateWorking
		}
	case hookproto.EventSubagentStop:
		t.finishSubagent(e.AgentID, e.At)
	case hookproto.EventStop:
		if main {
			return t.stop(e)
		}
		t.touchSubagent(e, true)
	case hookproto.EventStopFailure, hookproto.EventInterrupt:
		if main {
			t.endForeground(e.At)
			s.clearTools("")
			s.clearWaits("")
			s.BackgroundTasks, s.TurnEnded, s.TurnDone = 0, true, false
			s.State = StateIdle
			if s.running() {
				s.State = StateWorking
			}
		}
	case hookproto.EventSessionEnd:
		if main {
			t.endSubagents(e.At)
			// Remember the open calls: each may still report its own end.
			for _, tool := range slices.Clone(s.Tools) {
				s.finishTool(tool.ID)
			}
			s.Tools, s.Waits, s.BackgroundTasks, s.TurnEnded = nil, nil, 0, true
			s.State = StateEnded
		}
	}

	return ""
}

// applyStale keeps the sub-agent list right for events that arrive out of
// order; the session's state stays as it is.
func (t *transition) applyStale(e hookproto.Event) {
	switch {
	// A handback older than what its agent did since says nothing, and must
	// not add it.
	case e.AgentID == "" || t.s.State == StateEnded || handsBack(e):
	case e.Event == hookproto.EventSubagentStop:
		t.finishSubagent(e.AgentID, e.At)
	default:
		t.touchSubagent(e, false)
	}
}

// prompt starts the turn of a prompt the user sent.
func (t *transition) prompt(e hookproto.Event) {
	s := t.s
	s.BlockedThisTurn, s.TurnEnded, s.TurnDone = false, false, false
	t.endForeground(e.At)
	s.clearTools("")
	s.clearWaits("")
	if e.PromptID == "" || e.PromptID != s.CommandPrompt {
		s.Command, s.CommandPrompt = "", ""
	}
	s.PromptID = e.PromptID
	if p := s.Plan; p != nil && p.Finished() && !p.Rearmed {
		// The note takes the place of the reminder.
		p.Rearmed, s.Reminded, s.CallsSincePlan, t.note = true, true, 0, true
		t.add(ChangeReminded, map[string]string{})
	}
	s.State = StateWorking
}

// report handles a background agent's report, which arrives as a prompt: after
// a turn it starts one, during a turn it is only activity. The user's command
// and the plan stay as they are, and so do the other sub-agents.
func (t *transition) report() {
	s := t.s
	if s.TurnEnded {
		s.BlockedThisTurn, s.TurnEnded = false, false
		s.clearWaits("")
	}
	s.State, s.TurnDone = StateWorking, false
}

// handsBack reports whether a sub-agent delivered its report, which ends it.
func handsBack(e hookproto.Event) bool {
	return e.Event == hookproto.EventPostToolUse && e.Tool == hookproto.ToolSubagentHandback && e.AgentID != ""
}

// endSpawned ends the agent a call saw finish, whatever order the call's end
// arrives in, unless that agent has been heard from since.
func (t *transition) endSpawned(e hookproto.Event) {
	if e.Event != hookproto.EventPostToolUse || e.SpawnedAgent == "" || e.SpawnedBackground {
		return
	}
	if a := t.s.subagent(e.SpawnedAgent); a != nil && !a.LastClientAt.After(e.At) {
		t.finishSubagent(e.SpawnedAgent, e.At)
	}
}

// active handles a tool starting or finishing.
func (t *transition) active(e hookproto.Event) {
	s := t.s
	if e.AgentID == "" {
		s.TurnEnded, s.TurnDone = false, false
	} else {
		t.touchSubagent(e, true)
	}
	s.State = StateWorking
}

func (t *transition) stop(e hookproto.Event) string {
	s := t.s
	s.clearTools("")
	s.clearWaits("")
	background := e.BackgroundTasks
	if e.AgentsListed {
		background = max(0, background-t.takeList(e))
	}
	s.BackgroundTasks, s.TurnEnded, s.TurnDone = background, true, false
	if ids := s.inProgress(); len(ids) > 0 && !e.StopHookActive && !s.BlockedThisTurn &&
		e.BackgroundTasks == 0 && !s.running() {
		s.BlockedThisTurn, s.TurnEnded = true, false
		s.State = StateWorking
		list := strings.Join(ids, ", ")
		t.add(ChangeStopBlocked, map[string]string{"ids": list})

		return stopText(list)
	}
	s.TurnDone = !t.awaited
	if s.BackgroundTasks > 0 || s.running() || t.awaited {
		s.State = StateWorking
	} else {
		s.State = StateIdle
	}

	return ""
}

// takeList brings the sub-agents in line with the background agents a stop
// lists, and returns how many it lists. Those it leaves out are over, unless
// heard from after it was sent or waited for by one that keeps running.
func (t *transition) takeList(e hookproto.Event) int {
	s := t.s
	listed := map[string]bool{}
	for _, id := range e.BackgroundAgents {
		listed[id] = true
	}
	keep := s.keptByList(listed, e.At)
	for _, a := range s.Subagents {
		if a.EndedAt == nil && !keep[a.ID] {
			t.endSubagent(a.ID, e.At)
		}
	}
	for _, id := range e.BackgroundAgents {
		a := s.subagent(id)
		if a == nil {
			t.addSubagent(id, "")
			a = s.subagent(id)
		}
		if a.EndedAt == nil || a.EndedClientAt.Before(e.At) {
			a.EndedAt, a.LastEventAt = nil, t.now
		} else {
			// It ended after the stop was sent: its report is still to come.
			t.awaited = true
		}
		a.Listed = true
	}

	return len(listed)
}

// keptByList names the sub-agents a stop's list does not end: the listed ones,
// those heard from after it was sent, and the foreground agents of these, which
// Claude Code does not list: each started during a running call of its parent
// to spawn one.
func (s *Session) keptByList(listed map[string]bool, sentAt time.Time) map[string]bool {
	keep := maps.Clone(listed)
	for _, a := range s.Subagents {
		if a.LastClientAt.After(sentAt) {
			keep[a.ID] = true
		}
	}
	// A kept agent keeps its own in turn, however deep.
	for more := true; more; {
		more = false
		for _, a := range s.Subagents {
			if a.EndedAt == nil && !keep[a.ID] && slices.ContainsFunc(s.Tools, func(tool ToolInFlight) bool {
				return tool.AgentID != a.ID && keep[tool.AgentID] && spawns(tool.Name) &&
					!a.StartedAt.Before(tool.StartedAt.Add(-asyncStartSlack))
			}) {
				keep[a.ID], more = true, true
			}
		}
	}

	return keep
}

// spawns reports whether a tool starts a sub-agent.
func spawns(tool string) bool { return tool == "Agent" || tool == "Task" }

// finishSubagent ends a sub-agent whose end was reported. A listed one that
// ends after the turn sends the main agent a report, which starts a turn: the
// session stays working for it, and turns quiet if it never comes.
func (t *transition) finishSubagent(id string, clientAt time.Time) {
	s := t.s
	if a := s.subagent(id); a != nil && a.Listed && s.TurnEnded {
		t.awaited = true
		// Another end of an agent already over says nothing new.
		if a.EndedAt == nil {
			s.TurnDone = false
		}
	}
	t.endSubagent(id, clientAt)
	t.settle()
}

// settle makes a session idle once its turn is over and nothing runs any more.
func (t *transition) settle() {
	s := t.s
	if !t.awaited && s.State == StateWorking && s.TurnEnded && s.BackgroundTasks == 0 && !s.running() {
		s.State = StateIdle
	}
}

// remind reports whether this event must carry the reminder to make a plan.
// Only finished calls can carry it: their hook waits for the reply.
func (t *transition) remind(e hookproto.Event) bool {
	s := t.s
	finished := e.Event == hookproto.EventPostToolUse || e.Event == hookproto.EventPostToolUseFailure
	if !finished || e.AgentID != "" || isPlanTool(e.Tool) ||
		s.Reminded || s.CallsSincePlan < reminderAfter || (s.Plan != nil && !s.Plan.Rearmed) {
		return false
	}
	s.Reminded = true
	t.add(ChangeReminded, map[string]string{})

	return true
}

func isPlanTool(name string) bool {
	return name == hookproto.ToolPlanSet || name == hookproto.ToolPlanUpdate
}

// identify takes over what the main agent's event says about the session. The
// directory is the one the session was started or resumed in: resuming it means
// going back there, and the agent may since have moved, even into a worktree that
// is deleted later. The project is that directory's too; the branch may also come
// from elsewhere in the project, such as a worktree. A session that a sub-agent
// registered has that one's directory, so the main agent's first event replaces it.
func (s *Session) identify(e hookproto.Event, first bool) {
	started := e.Event == hookproto.EventSessionStart && e.Source != "compact"
	if e.CWD != "" && (started || first || s.CWD == "") {
		s.CWD = e.CWD
	}
	project := clip(e.Project)
	if project != "" && (e.CWD == s.CWD || project == s.Project) {
		s.Project, s.Branch = project, clip(e.Branch)
	}
	if e.Model != "" {
		s.Model = clip(e.Model)
	}
}

// startIsObsolete reports whether a tool start arrived after the tool, its
// turn or its sub-agent was already over.
func (s *Session) startIsObsolete(e hookproto.Event) bool {
	if e.ToolUseID != "" && slices.Contains(s.FinishedTools, e.ToolUseID) {
		return true
	}
	if e.At.IsZero() {
		return false
	}
	// The main agent's turns say nothing about sub-agents, which may go on in
	// the background. A large step back is a new client clock, which order has
	// already handled.
	if e.AgentID == "" && e.At.Before(s.TurnEndClientAt) {
		return true
	}

	return s.subagentOver(e)
}

// wasCutOff reports whether a finished call is one that the end of its turn,
// sub-agent or session had already closed. An interrupted call still reports its
// own end, which is not a sign of new work. In an ended session that holds for
// every call known to be closed. A timeout or End does not record the open
// calls, so one of them finishing afterwards reopens the session.
func (s *Session) wasCutOff(e hookproto.Event) bool {
	if !slices.Contains(s.FinishedTools, e.ToolUseID) {
		return false
	}
	if s.State == StateEnded {
		return true
	}
	if e.AgentID == "" {
		return s.TurnEnded
	}
	a := s.subagent(e.AgentID)

	return a != nil && a.EndedAt != nil
}

// subagentOver reports whether an event was sent before its sub-agent ended.
func (s *Session) subagentOver(e hookproto.Event) bool {
	a := s.subagent(e.AgentID)

	return a != nil && a.EndedAt != nil && e.At.Before(a.EndedClientAt)
}

func (s *Session) startTool(e hookproto.Event, now time.Time) {
	if e.ToolUseID == "" || slices.ContainsFunc(s.Tools, func(t ToolInFlight) bool { return t.ID == e.ToolUseID }) {
		return
	}
	s.Tools = append(s.Tools, ToolInFlight{
		ID: e.ToolUseID, AgentID: e.AgentID, Name: clip(e.Tool), StartedAt: now, ClientAt: e.At,
	})
	s.Tools = s.Tools[max(0, len(s.Tools)-MaxTools):]
}

func (s *Session) finishTool(id string) {
	if id == "" {
		return
	}
	s.Tools = slices.DeleteFunc(s.Tools, func(t ToolInFlight) bool { return t.ID == id })
	if !slices.Contains(s.FinishedTools, id) {
		s.FinishedTools = append(s.FinishedTools, id)
		s.FinishedTools = s.FinishedTools[max(0, len(s.FinishedTools)-MaxFinishedTools):]
	}
}

// clearTools closes the calls of one agent; "" is the main agent.
func (s *Session) clearTools(agentID string) {
	for _, t := range slices.Clone(s.Tools) {
		if t.AgentID == agentID {
			s.finishTool(t.ID)
		}
	}
}

// CurrentTool is the longest-running tool of the main agent, or else of a
// sub-agent.
func CurrentTool(s *Session) (ToolInFlight, bool) {
	var best ToolInFlight
	found := false
	for _, t := range s.Tools {
		better := !found || (t.AgentID == "" && best.AgentID != "") ||
			((t.AgentID == "") == (best.AgentID == "") && t.StartedAt.Before(best.StartedAt))
		if better {
			best, found = t, true
		}
	}

	return best, found
}

func (s *Session) subagent(id string) *Subagent {
	for i := range s.Subagents {
		if s.Subagents[i].ID == id {
			return &s.Subagents[i]
		}
	}

	return nil
}

func (s *Session) running() bool {
	return slices.ContainsFunc(s.Subagents, func(a Subagent) bool { return a.EndedAt == nil })
}

// touchSubagent records activity of a sub-agent, adding it if its start was
// missed. An ended one is only revived by newer activity.
func (t *transition) touchSubagent(e hookproto.Event, revive bool) {
	s := t.s
	if e.AgentID == "" {
		return
	}
	a := s.subagent(e.AgentID)
	if a == nil {
		t.addSubagent(e.AgentID, clip(e.AgentType))

		return
	}
	if a.Type == "" { // added by a stop's list
		a.Type = clip(e.AgentType)
	}
	if a.EndedAt != nil {
		if !revive {
			return
		}
		a.EndedAt = nil
	}
	a.LastEventAt = t.now
}

func (t *transition) addSubagent(id, kind string) {
	s := t.s
	if len(s.Subagents) >= MaxSubagents {
		// Make room by forgetting the oldest ended one.
		i := max(0, slices.IndexFunc(s.Subagents, func(a Subagent) bool { return a.EndedAt != nil }))
		s.Subagents = slices.Delete(s.Subagents, i, i+1)
	}
	s.Subagents = append(s.Subagents, Subagent{ID: id, Type: kind, StartedAt: t.now, LastEventAt: t.now})
	t.add(ChangeSubagentStarted, map[string]string{"id": id, "type": kind})
}

func (t *transition) endSubagent(id string, clientAt time.Time) {
	a := t.s.subagent(id)
	if a == nil {
		return
	}
	if a.EndedAt != nil {
		// Events sent before the latest stop are still obsolete.
		if clientAt.After(a.EndedClientAt) {
			a.EndedClientAt = clientAt
		}

		return
	}
	at := t.now
	a.EndedAt, a.EndedClientAt = &at, clientAt
	t.s.clearTools(id)
	t.s.clearWaits(id)
	t.add(ChangeSubagentEnded, map[string]string{"id": id})
}

func (t *transition) endSubagents(clientAt time.Time) {
	for _, a := range t.s.Subagents {
		t.endSubagent(a.ID, clientAt)
	}
}

// endForeground ends the sub-agents the main agent is waiting for, which an
// interrupt or a new prompt stops with it: those that started after a call to
// spawn one that is still running. Others go on in the background. It must run
// before the main agent's tools are cleared.
func (t *transition) endForeground(clientAt time.Time) {
	var since time.Time
	for _, tool := range t.s.Tools {
		spawning := tool.AgentID == "" && spawns(tool.Name)
		if spawning && (since.IsZero() || tool.StartedAt.Before(since)) {
			since = tool.StartedAt
		}
	}
	if since.IsZero() {
		return
	}
	for _, a := range t.s.Subagents {
		if a.EndedAt == nil && !a.StartedAt.Before(since.Add(-asyncStartSlack)) {
			t.endSubagent(a.ID, clientAt)
		}
	}
}

// Sweep applies the timeouts that are due at now. It returns changes only for
// what belongs in the timeline; Pinned also changes with time alone.
func Sweep(s *Session, now time.Time, idleEnd time.Duration) []Change {
	if s.State == StateEnded {
		return nil
	}
	s.notAfter(now)
	t := begin(s, now)
	calls, tasks := len(s.Tools), s.BackgroundTasks
	s.Tools = slices.DeleteFunc(s.Tools, func(tool ToolInFlight) bool { return now.Sub(tool.StartedAt) >= LongRunningLimit })
	oldTool := len(s.Tools) < calls
	expired := false
	for _, a := range s.Subagents {
		limit := SubagentTimeout
		switch {
		case slices.ContainsFunc(s.Waits, func(w Wait) bool { return w.AgentID == a.ID }):
			// It is silent because the user has not answered yet.
			limit = WaitingEndAfter
		case a.Listed || slices.ContainsFunc(s.Tools, func(tool ToolInFlight) bool { return tool.AgentID == a.ID }):
			// A long build is not a lost sub-agent.
			limit = LongRunningLimit
		}
		if a.EndedAt == nil && now.Sub(a.LastEventAt) >= limit {
			t.endSubagent(a.ID, time.Time{})
			expired = true
		}
	}
	silent := now.Sub(s.LastEventAt)
	busy := s.running()
	// Nothing is left that is known to run.
	unheard := func() bool {
		return s.State == StateWorking && !busy && silent >= UnconfirmedAfter && len(s.Tools) == 0 &&
			(s.BackgroundTasks == 0 || silent >= LongRunningLimit)
	}
	// Work given up in silence may still be running or have failed: that is not
	// the end of a turn, even if the stop has come.
	lost := oldTool || s.BackgroundTasks > 0 || s.lostListed()
	quiet := func() { s.State, s.BackgroundTasks, s.LostWork = StateQuiet, 0, lost }
	if lost && unheard() {
		quiet()
	}
	if expired {
		// An agent given up only now counts as much.
		lost = lost || s.lostListed()
		if lost && unheard() {
			quiet()
		}
		t.settle()
		t.resolve()
	}
	if unheard() {
		quiet()
	}
	resting := s.State == StateIdle || s.State == StateQuiet
	if !busy && (resting && silent >= idleEnd || s.State == StateWaiting && silent >= WaitingEndAfter) {
		s.State, s.Tools, s.Waits, s.BackgroundTasks = StateEnded, nil, nil, 0
	}
	// The end of what a timeout gave up was not seen, so nothing is finished.
	if oldTool || expired || s.BackgroundTasks < tasks {
		s.TurnDone = false
	}

	return t.commit("")
}

// lostListed reports whether a listed sub-agent was given up for its silence
// since the session was last heard from.
func (s *Session) lostListed() bool {
	return slices.ContainsFunc(s.Subagents, func(a Subagent) bool {
		// The sweeper's ends have no client time.
		return a.Listed && a.EndedAt != nil && a.EndedClientAt.IsZero() && a.EndedAt.After(s.LastEventAt) &&
			a.EndedAt.Sub(a.LastEventAt) >= LongRunningLimit
	})
}

// notAfter moves the times that timeouts are measured from back to now. They
// are in the future after the server's clock has been set back, and nothing
// would time out until it caught up.
func (s *Session) notAfter(now time.Time) {
	limit := func(t *time.Time) {
		if t.After(now) {
			*t = now
		}
	}
	limit(&s.StateSince)
	limit(&s.LastEventAt)
	for i := range s.Tools {
		limit(&s.Tools[i].StartedAt)
	}
	for i := range s.Subagents {
		limit(&s.Subagents[i].LastEventAt)
	}
}

// End closes a session at once, as when its machine's key is revoked.
func End(s *Session, now time.Time) []Change {
	if s.State == StateEnded {
		return nil
	}
	t := begin(s, now)
	// The end is a guess: forget the open calls rather than record them as closed.
	s.Tools = nil
	t.endSubagents(time.Time{})
	s.State, s.Tools, s.Waits, s.BackgroundTasks = StateEnded, nil, nil, 0

	return t.commit("")
}

// Unconfirmed reports whether work known to run was given up after a long
// silence, so that nobody knows how it went.
func Unconfirmed(s *Session) bool { return s.State == StateQuiet && s.LostWork }

// Finished reports whether the agent ended its turn on its own with no plan
// item left open.
func Finished(s *Session) bool {
	return s.TurnDone && s.State == StateIdle && (s.Plan == nil || s.Plan.Finished())
}

// Pinned reports whether the session belongs on top because it waits for the user.
func Pinned(s *Session, now time.Time) bool {
	return s.State == StateWaiting && now.Sub(s.StateSince) < UnpinAfter
}

// clip makes a short label from agent-supplied text.
func clip(v string) string {
	v = clean(v, false)
	if runes := []rune(v); len(runes) > maxFieldRunes {
		return string(runes[:maxFieldRunes])
	}

	return v
}

// clean turns control characters into spaces, removes invisible ones and trims.
func clean(v string, multiline bool) string {
	v = strings.ToValidUTF8(v, "�")
	if multiline {
		v = strings.ReplaceAll(v, "\r\n", "\n")
	}
	v = strings.Map(func(r rune) rune {
		if hookproto.Invisible(r) {
			return -1
		}
		if unicode.IsControl(r) && (!multiline || r != '\n' && r != '\t') {
			return ' '
		}

		return r
	}, v)

	return strings.TrimSpace(v)
}

func itoa(n int) string { return strconv.Itoa(n) }
