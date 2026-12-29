package domain

import (
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

func TestSubagentWithToolInFlight(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	r.pre("Bash", "s1", agent("a1"))
	r.apply(hookproto.EventStop)
	r.wait(31 * time.Minute)
	r.sweep()
	r.want(StateWorking)
	r.wantTools("s1")
	if !r.s.running() || Unconfirmed(r.s) {
		t.Fatalf("sub-agent with a long build: %+v", r.s.Subagents)
	}
	r.wait(90 * time.Minute)
	r.sweep()
	r.wantTools()
	if r.s.running() {
		t.Errorf("still running after 2 h: %+v", r.s.Subagents)
	}
	r.want(StateQuiet)
	if !Unconfirmed(r.s) {
		t.Error("the build was given up, not finished")
	}
}

// A background sub-agent goes on after the main agent's turn.
func TestSubagentStartAfterStopIsKept(t *testing.T) {
	r := in(t, StateWorking)
	r.apply(hookproto.EventSubagentStart, agent("a1"))
	sent := r.client().Add(500 * time.Millisecond)
	r.apply(hookproto.EventStop, background(1))
	r.pre("Bash", "s1", agent("a1"), sentAt(sent))
	r.wantTools("s1")
}
