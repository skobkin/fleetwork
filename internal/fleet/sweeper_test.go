package fleet_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
)

func changed(id int64) []string { return []string{fmt.Sprintf("changed %d", id)} }

func (w *world) expect(what string, want []string) {
	w.t.Helper()
	w.sweep()
	if got := w.notes.take(); !slices.Equal(got, want) {
		w.t.Errorf("%s: notified %v, want %v", what, got, want)
	}
}

func TestSweepAppliesTimeouts(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	id := w.only().ID
	w.notes.all()

	w.expect("fresh", nil)
	w.clock.Advance(domain.UnconfirmedAfter)
	w.expect("quiet", changed(id))
	if r := w.only(); r.State != domain.StateQuiet {
		t.Fatalf("state %s", r.State)
	}
	w.expect("unchanged", nil)
	w.clock.Advance(4 * time.Hour)
	w.expect("ended", changed(id))
	if len(w.sessions()) != 0 {
		t.Fatal("not ended")
	}
	w.expect("gone", nil)
}

// Unconfirmed, Pinned and badges change with time alone.
func TestSweepNotifiesTimeFlags(t *testing.T) {
	t.Run("unconfirmed", func(t *testing.T) {
		w := newWorld(t)
		m := w.machine("one")
		w.send(m, hookproto.EventPreToolUse, tool("t1"))
		id := w.only().ID
		w.notes.all()
		w.expect("fresh", nil)
		w.clock.Advance(domain.UnconfirmedAfter)
		w.expect("unconfirmed", changed(id))
		w.expect("still", nil)
		if w.only().State != domain.StateWorking {
			t.Error("state changed")
		}
	})
	t.Run("pinned", func(t *testing.T) {
		w := newWorld(t)
		m := w.machine("one")
		w.send(m, hookproto.EventPermissionRequest)
		id := w.only().ID
		w.notes.all()
		// No sweep in between: the event itself is the baseline.
		w.clock.Advance(domain.UnpinAfter)
		w.expect("unpinned", changed(id))
		w.expect("still", nil)
	})
	t.Run("stale badge", func(t *testing.T) {
		w := newWorld(t)
		m := w.machine("one")
		w.send(m, hookproto.EventPermissionRequest)
		if _, err := w.svc.SetPlan(context.Background(), m, me, plan("a")); err != nil {
			t.Fatal(err)
		}
		id := w.only().ID
		w.notes.all()
		w.expect("fresh", nil)
		w.clock.Advance(31 * time.Minute)
		w.expect("stale", changed(id))
		w.expect("still", nil)
	})
}

// `fleetwork keys revoke` is another process with its own store.
func TestSweepNoticesRevocationElsewhere(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("aaaa"), w.machine("bbbb")
	w.send(a, hookproto.EventUserPromptSubmit)
	id := w.only().ID
	w.sweep()
	w.send(a, hookproto.EventUserPromptSubmit, func(e *hookproto.Event) { e.SessionID = "s2" })
	second := w.sessions()[1].ID
	w.notes.all()

	other := w.open()
	if _, err := other.RevokeKey(context.Background(), a, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	w.sweep()
	got := w.notes.all()
	slices.Sort(got)
	want := []string{fmt.Sprintf("changed %d", id), fmt.Sprintf("changed %d", second), "machines"}
	if !slices.Equal(got, want) {
		t.Errorf("notified %v, want %v", got, want)
	}
	w.expect("once", nil)

	// A machine without sessions changes only the machine list.
	if _, err := other.RevokeKey(context.Background(), b, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	w.sweep()
	if got := w.notes.all(); !slices.Equal(got, []string{"machines"}) {
		t.Errorf("notified %v", got)
	}
}

func TestSweepDoesNotRepeatEndingsByEvents(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	w.sweep()
	w.send(m, hookproto.EventSessionEnd)
	w.notes.all()
	w.expect("after SessionEnd", nil)
}

func TestPruneRemovesOldSessions(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	id := w.only().ID
	w.send(m, hookproto.EventSessionEnd)
	w.notes.all()

	w.clock.Advance(29 * 24 * time.Hour)
	if err := w.svc.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.notes.all(); len(got) != 0 {
		t.Fatalf("notified %v", got)
	}
	w.clock.Advance(2 * 24 * time.Hour)
	if err := w.svc.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.notes.all(); !slices.Equal(got, []string{fmt.Sprintf("removed [%d]", id)}) {
		t.Errorf("notified %v", got)
	}
}

func TestRunSweepsAtStartAndStops(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	w.notes.all()
	w.clock.Advance(domain.UnconfirmedAfter)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	w.notes.onCall = cancel
	go func() { done <- w.svc.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if w.only().State != domain.StateQuiet {
		t.Error("no sweep at start")
	}
}

func TestSweepChecksAgainBeforeWriting(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	id := w.only().ID
	w.notes.all()
	w.clock.Advance(domain.UnconfirmedAfter)
	// The sweeper reads the clock between reading the sessions and writing:
	// let an event arrive right there.
	w.clock.onNow = func() { w.send(m, hookproto.EventUserPromptSubmit) }
	w.expect("event in between", changed(id))
	if r := w.only(); r.State != domain.StateWorking {
		t.Errorf("state %s", r.State)
	}
}

func TestRunSurvivesPanic(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventSessionEnd)
	w.send(m, hookproto.EventUserPromptSubmit, func(e *hookproto.Event) { e.SessionID = "s2" })
	w.clock.Advance(31 * 24 * time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.notes.onSession = func(int64) { panic("sweep") }
	// Pruning follows the sweep that panics.
	w.notes.onCall = cancel
	done := make(chan error)
	go func() { done <- w.svc.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}
