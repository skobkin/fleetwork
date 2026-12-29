package fleet_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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
	if !errors.Is(err, fleet.ErrSessionBudget) {
		t.Fatalf("over budget: %v", err)
	}
	if got := len(w.sessions()); got != 1 {
		t.Errorf("%d open sessions", got)
	}
	// Sessions that exist go on reporting, ended ones too.
	w.send(m, hookproto.EventStop, session("open"))
	w.send(m, hookproto.EventUserPromptSubmit, session("s0"))
	// A new session every 86.4 s.
	w.clock.Advance(87 * time.Second)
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

// One warning per machine, budget and day tells the operator without filling
// the log.
func TestSpentBudgetsAreLogged(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	w := newWorld(t)
	one, two := w.machine("secret-name"), w.machine("two")
	refuse := func(machine int64, id string) {
		t.Helper()
		if err := w.svc.SpendPlanBytes(machine, 20_000_001); err == nil {
			t.Fatal("plan bytes accepted")
		}
		if id == "" {
			return
		}
		e := w.event(hookproto.EventSessionStart, func(e *hookproto.Event) { e.SessionID = id })
		if _, err := w.svc.HandleEvent(context.Background(), machine, e); !errors.Is(err, fleet.ErrSessionBudget) {
			t.Fatalf("session accepted: %v", err)
		}
	}
	for i := range 1000 {
		w.send(one, hookproto.EventSessionEnd, func(e *hookproto.Event) { e.SessionID = fmt.Sprintf("s%d", i) })
	}
	log.Reset()
	for range 3 {
		refuse(one, "late-session")
		refuse(two, "")
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines:\n%s", len(lines), log.String())
	}
	for _, want := range []string{
		fmt.Sprintf(`budget="plan data" machine=%d`, one), fmt.Sprintf(`budget="plan data" machine=%d`, two),
		fmt.Sprintf(`budget="new sessions" machine=%d`, one),
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("missing %s in\n%s", want, log.String())
		}
	}
	for _, content := range []string{"secret-name", "late-session", "20000001", "/home"} {
		if strings.Contains(log.String(), content) {
			t.Errorf("logged %q:\n%s", content, log.String())
		}
	}
	log.Reset()
	w.clock.Advance(23 * time.Hour)
	refuse(two, "")
	if log.Len() != 0 {
		t.Errorf("warned again within a day: %s", log.String())
	}
	w.clock.Advance(time.Hour)
	refuse(two, "")
	if strings.Count(log.String(), "level=WARN") != 1 {
		t.Errorf("no warning the next day: %s", log.String())
	}
}
