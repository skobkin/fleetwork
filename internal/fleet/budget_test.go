package fleet_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
)

func TestPlanBytesPerDay(t *testing.T) {
	w := newWorld(t)
	one, two := w.machine("one"), w.machine("two")
	if err := w.svc.SpendPlanBytes(one, 20_000_000); err != nil {
		t.Fatal(err)
	}
	var forAgent domain.InputError
	if err := w.svc.SpendPlanBytes(one, 1); !errors.As(err, &forAgent) {
		t.Fatalf("over budget: %v", err)
	}
	if err := w.svc.SpendPlanBytes(two, 1); err != nil {
		t.Errorf("another machine: %v", err)
	}
	// The budget comes back over a day.
	w.clock.Advance(24 * time.Hour / 20)
	if err := w.svc.SpendPlanBytes(one, 999_999); err != nil {
		t.Errorf("after a twentieth of a day: %v", err)
	}
	if err := w.svc.SpendPlanBytes(one, 10_000); err == nil {
		t.Error("more than came back")
	}
}

func TestNewSessionsPerDay(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	session := func(id string) func(*hookproto.Event) {
		return func(e *hookproto.Event) { e.SessionID = id }
	}
	w.send(m, hookproto.EventUserPromptSubmit, session("open"))
	for i := range 999 {
		w.send(m, hookproto.EventSessionEnd, session(fmt.Sprintf("s%d", i)))
	}
	_, err := w.svc.HandleEvent(context.Background(), m, w.event(hookproto.EventSessionStart, session("late")))
	var spent fleet.SessionBudgetError
	if !errors.As(err, &spent) || spent.RetryAfter <= 86*time.Second || spent.RetryAfter > 87*time.Second {
		t.Fatalf("over budget: %v %v", err, spent.RetryAfter)
	}
	if got := len(w.sessions()); got != 1 {
		t.Errorf("%d open sessions", got)
	}
	// Sessions that exist go on reporting, ended ones too.
	w.send(m, hookproto.EventStop, session("open"))
	w.send(m, hookproto.EventUserPromptSubmit, session("s0"))
	w.clock.Advance(spent.RetryAfter)
	w.send(m, hookproto.EventSessionStart, session("late"))
}

func TestArchivedPlansPerSession(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	for i := range 30 {
		// No known ID: each call starts a new plan.
		if _, err := w.svc.SetPlan(context.Background(), m, me, plan(fmt.Sprint("item ", i), "other")); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := w.store.Session(context.Background(), w.only().ID)
	if err != nil {
		t.Fatal(err)
	}
	// The current plan and the 20 newest archived ones.
	if n := len(detail.Plans); n != 21 || detail.Plans[0].ID != 30 || detail.Plans[n-1].ID != 10 {
		t.Fatalf("%d plans, %d to %d", n, detail.Plans[n-1].ID, detail.Plans[0].ID)
	}
	if len(detail.Plans[20].Items) != 2 {
		t.Errorf("items of the oldest: %+v", detail.Plans[20].Items)
	}
}
