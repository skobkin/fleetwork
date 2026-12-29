package domain

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

const (
	sequences = 3000
	steps     = 60
)

type call struct{ agent, tool, id string }

// sequence builds the events one session's agents might send. A call that is
// dropped from open without an event was declined by the user.
func sequence(rng *rand.Rand) []hookproto.Event {
	var (
		events []hookproto.Event
		open   []call
		at     = epoch
		next   int
	)
	pick := func(values ...string) string { return values[rng.IntN(len(values))] }
	emit := func(name, agentID string, edit func(*hookproto.Event)) {
		e := hookproto.Event{V: 1, Harness: "claude", Event: name, At: at, SessionID: "s1", AgentID: agentID, CWD: "/src/x"}
		if edit != nil {
			edit(&e)
		}
		events = append(events, e)
	}
	about := func(c call) func(*hookproto.Event) {
		return func(e *hookproto.Event) { e.Tool, e.ToolUseID = c.tool, c.id }
	}
	for range steps {
		switch r := rng.IntN(100); {
		case r < 1:
			at = at.Add([]time.Duration{20 * time.Minute, 3 * time.Hour, 25 * time.Hour}[rng.IntN(3)])
		case r < 40:
			at = at.Add(time.Duration(rng.IntN(1500)) * time.Millisecond)
		default:
			at = at.Add(time.Duration(rng.IntN(6000)) * time.Millisecond)
		}
		agentID := pick("", "", "", "a1", "a2")
		switch r := rng.IntN(100); {
		case r < 25:
			next++
			c := call{agentID, pick("Bash", "Read", "Agent", hookproto.ToolAskUserQuestion), "t" + itoa(next)}
			open = append(open, c)
			emit(hookproto.EventPreToolUse, c.agent, about(c))
		case r < 30 && agentID != "":
			emit(hookproto.EventPostToolUse, agentID, func(e *hookproto.Event) { e.Tool = hookproto.ToolSubagentHandback })
		case r < 32:
			emit(hookproto.EventPostToolUse, agentID, func(e *hookproto.Event) {
				e.Tool, e.SpawnedAgent, e.SpawnedBackground = "Agent", pick("a1", "a2"), rng.IntN(2) == 0
			})
		case r < 55 && len(open) > 0:
			i := rng.IntN(len(open))
			c := open[i]
			switch p := rng.IntN(10); {
			case p < 4:
				emit(pick(hookproto.EventPostToolUse, hookproto.EventPostToolUseFailure), c.agent, about(c))
				open = slices.Delete(open, i, i+1)
			case p < 5:
				emit(hookproto.EventPermissionDenied, c.agent, about(c))
				open = slices.Delete(open, i, i+1)
			case p < 6:
				open = slices.Delete(open, i, i+1) // declined in silence
			default:
				emit(hookproto.EventPermissionRequest, c.agent, func(e *hookproto.Event) { e.Tool = c.tool })
			}
		case r < 60:
			emit(hookproto.EventNotification, "", func(e *hookproto.Event) {
				e.Notification = pick("permission_prompt", "elicitation_dialog", "idle_prompt")
			})
		case r < 68:
			emit(hookproto.EventSubagentStart, pick("a1", "a2"), nil)
		case r < 76:
			emit(hookproto.EventSubagentStop, pick("a1", "a2"), nil)
		case r < 82:
			emit(hookproto.EventUserPromptSubmit, "", func(e *hookproto.Event) { e.Report = rng.IntN(3) == 0 })
		case r < 89:
			emit(hookproto.EventStop, "", func(e *hookproto.Event) {
				e.BackgroundTasks = rng.IntN(5) / 4
				if e.AgentsListed = rng.IntN(2) == 0; e.AgentsListed && rng.IntN(2) == 0 {
					e.BackgroundTasks++
					e.BackgroundAgents = []string{pick("a1", "a2", "a3")}
				}
			})
		case r < 93:
			emit(pick(hookproto.EventInterrupt, hookproto.EventStopFailure), "", nil)
		case r < 95:
			emit(hookproto.EventSessionEnd, "", nil)
		case r < 97:
			emit(hookproto.EventSessionStart, "", func(e *hookproto.Event) { e.Source = pick("resume", "compact") })
		default:
			emit("sweep", "", nil)
		}
	}
	// Hooks are separate processes: neighbours may swap.
	for i := 1; i < len(events); i++ {
		if events[i].At.Sub(events[i-1].At) < time.Second && rng.IntN(4) == 0 {
			events[i-1], events[i] = events[i], events[i-1]
			i++
		}
	}

	return events
}

func violation(s *Session, e hookproto.Event) string {
	switch {
	case (len(s.Waits) > 0) != (s.State == StateWaiting):
		return "an open question and waiting must go together"
	case s.State == StateEnded && (len(s.Tools) > 0 || s.BackgroundTasks > 0 || s.running()):
		return "an ended session has something in flight"
	case s.State == StateWorking && s.TurnEnded && s.BackgroundTasks == 0 && !s.running() && len(s.Tools) == 0 &&
		// A listed agent's report is awaited.
		!slices.ContainsFunc(s.Subagents, func(a Subagent) bool { return a.Listed }):
		return "working although the turn is over and nothing runs"
	case s.LostWork && (s.State != StateQuiet || s.running() || len(s.Tools) > 0 || s.BackgroundTasks > 0):
		return "lost work outside a quiet session with nothing running"
	case e.Event == hookproto.EventPreToolUse && slices.ContainsFunc(s.Waits, func(w Wait) bool {
		return w.AgentID == e.AgentID && !w.At.IsZero() && e.At.Sub(w.At) >= declinedAfter
	}):
		return "a declined question outlived a later call"
	}

	return ""
}

func TestRandomSequences(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for n := range sequences {
		events := sequence(rng)
		s := &Session{MachineID: 1, Harness: "claude", HarnessSessionID: "s1"}
		now := epoch
		for i, e := range events {
			if e.At.After(now) {
				now = e.At
			}
			if e.Event == "sweep" {
				Sweep(s, now, idleEnd)
			} else {
				ApplyEvent(s, e, now)
			}
			if problem := violation(s, e); problem != "" {
				for _, past := range events[max(0, i-8) : i+1] {
					t.Logf("%s %-18s agent=%q tool=%q id=%q", past.At.Format("15:04:05.000"), past.Event, past.AgentID, past.Tool, past.ToolUseID)
				}
				t.Fatalf("sequence %d, event %d: %s (state %s, waits %+v, tools %+v)", n, i, problem, s.State, s.Waits, s.Tools)
			}
		}
	}
}
