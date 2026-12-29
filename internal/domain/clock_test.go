package domain

import (
	"testing"
	"time"
)

// Timeouts start again when the server's clock has been set back.
func TestSweepAfterTheClockWasSetBack(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ahead := now.Add(48 * time.Hour)

	s := &Session{State: StateWorking, StartedAt: ahead, StateSince: ahead, LastEventAt: ahead,
		Tools:     []ToolInFlight{{ID: "t", StartedAt: ahead}},
		Subagents: []Subagent{{ID: "a", StartedAt: ahead, LastEventAt: ahead}},
	}
	Sweep(s, now, time.Hour)
	for name, got := range map[string]time.Time{
		"last event": s.LastEventAt, "state since": s.StateSince,
		"tool": s.Tools[0].StartedAt, "sub-agent": s.Subagents[0].LastEventAt,
	} {
		if !got.Equal(now) {
			t.Errorf("%s: %v", name, got)
		}
	}
	Sweep(s, now.Add(LongRunningLimit), time.Hour)
	if s.State != StateEnded && s.State != StateQuiet {
		t.Errorf("a silent session is still %s", s.State)
	}

	waiting := &Session{State: StateWaiting, StartedAt: ahead, StateSince: ahead, LastEventAt: ahead}
	Sweep(waiting, now, time.Hour)
	if Pinned(waiting, now.Add(UnpinAfter)) {
		t.Error("still pinned")
	}
	Sweep(waiting, now.Add(WaitingEndAfter), time.Hour)
	if waiting.State != StateEnded {
		t.Errorf("waiting: %s", waiting.State)
	}
}
