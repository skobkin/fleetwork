package sqlite_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/persistence/sqlite"
)

// Lists load plans and sub-agents for all sessions at once; each session must
// get exactly its own.
func TestListsKeepEachSessionsOwn(t *testing.T) {
	store, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "fw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m, err := store.CreateMachine(t.Context(), "laptop", "abcdefgh", [32]byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := range 4 {
		session := fmt.Sprint("s", i)
		id, err := store.WithSession(t.Context(), m.ID, "claude", session, true,
			func(s *domain.Session) ([]domain.Change, error) {
				event := func(name, agent string) {
					domain.ApplyEvent(s, hookproto.Event{
						V: 1, Harness: "claude", Event: name, At: now, SessionID: session, AgentID: agent, CWD: "/src",
					}, now)
				}
				event("UserPromptSubmit", "")
				for a := range i {
					event("SubagentStart", fmt.Sprint("agent-", i, "-", a))
				}
				if i == 0 {
					return nil, nil
				}
				// An archived plan and a current one with i items.
				for _, goal := range []string{"old", "new"} {
					items := make([]domain.SetItem, i)
					for n := range items {
						items[n].Text = fmt.Sprint(goal, "-", i, "-", n)
					}
					if _, err := domain.SetPlan(s, domain.SetPlanInput{Goal: fmt.Sprint(goal, i), Items: items}, now); err != nil {
						return nil, err
					}
				}

				return nil, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	records, err := store.ActiveSessions(t.Context())
	if err != nil || len(records) != 4 {
		t.Fatalf("%d %v", len(records), err)
	}
	for i, r := range records {
		if r.ID != ids[i] || len(r.Subagents) != i {
			t.Errorf("session %d: id %d, %d sub-agents", i, r.ID, len(r.Subagents))
		}
		for a, sub := range r.Subagents {
			if sub.ID != fmt.Sprint("agent-", i, "-", a) {
				t.Errorf("session %d: %s", i, sub.ID)
			}
		}
		if i == 0 {
			if r.Plan != nil {
				t.Errorf("plan %+v", r.Plan)
			}

			continue
		}
		if r.Plan == nil || r.Plan.Goal != fmt.Sprint("new", i) || len(r.Plan.Items) != i {
			t.Errorf("session %d: %+v", i, r.Plan)

			continue
		}
		for n, it := range r.Plan.Items {
			if it.Text != fmt.Sprint("new-", i, "-", n) {
				t.Errorf("session %d item %d: %s", i, n, it.Text)
			}
		}
		detail, err := store.Session(t.Context(), r.ID)
		if err != nil || len(detail.Plans) != 2 || len(detail.Plans[1].Items) != i ||
			detail.Plans[1].Items[0].Text != fmt.Sprint("old-", i, "-0") {
			t.Errorf("session %d: %v %+v", i, err, detail.Plans)
		}
	}
}
