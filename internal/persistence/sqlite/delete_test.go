package sqlite

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"fleetwork/internal/domain"
)

// owned counts the rows that belong to the sessions of a machine, and those
// that belong to no session at all.
func owned(t *testing.T, s *Store, table string, machineID int64) int {
	t.Helper()
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` x LEFT JOIN sessions s ON s.id = x.session_id
		WHERE s.id IS NULL OR s.machine_id = ?`, machineID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}

	return n
}

func TestDeleteMachine(t *testing.T) {
	s := newStore(t)
	gone, kept := machine(t, s, "gone"), machine(t, s, "kept")
	open, _ := rich(t, s, gone.ID)
	ended := send(t, s, gone.ID, "over", event("UserPromptSubmit", now))
	send(t, s, gone.ID, "over", event("SessionEnd", now.Add(time.Minute)))
	other, _ := rich(t, s, kept.ID)
	tables := []string{"plans", "items", "subagents", "events"}
	before := map[string]int{}
	for _, table := range tables {
		if before[table] = owned(t, s, table, kept.ID); before[table] == 0 || owned(t, s, table, gone.ID) == 0 {
			t.Fatalf("%s: the test has nothing to delete or to keep", table)
		}
	}

	ids, err := s.DeleteMachine(ctx, gone.ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{open, ended}) {
		t.Errorf("sessions %v, want %d and %d", ids, open, ended)
	}
	for _, table := range tables {
		if n := owned(t, s, table, gone.ID); n != 0 {
			t.Errorf("%s: %d rows left", table, n)
		}
		if n := owned(t, s, table, kept.ID); n != before[table] {
			t.Errorf("%s: the other machine has %d rows, had %d", table, n, before[table])
		}
	}
	machines, err := s.Machines(ctx)
	if err != nil || len(machines) != 1 || machines[0].ID != kept.ID {
		t.Errorf("%+v %v", machines, err)
	}
	if _, err := s.Session(ctx, open); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted session: %v", err)
	}
	if _, err := s.Session(ctx, other); err != nil {
		t.Errorf("kept session: %v", err)
	}
	if _, err := s.DeleteMachine(ctx, gone.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("again: %v", err)
	}
	// The name is free again, and the new machine has none of the old sessions.
	if again := machine(t, s, "gone"); again.ID == gone.ID || again.OpenSessions != 0 {
		t.Errorf("%+v", again)
	}
}

// A write that comes after the deletion must be refused like one with a revoked
// key, and nothing may come back.
func TestWriteAfterDeleteMachine(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "gone")
	send(t, s, m.ID, "s1", event("UserPromptSubmit", now))
	if _, err := s.DeleteMachine(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	for _, create := range []bool{true, false} {
		_, err := s.WithSession(ctx, m.ID, "claude", "s1", create,
			func(*domain.Session) ([]domain.Change, error) { return nil, nil })
		if !errors.Is(err, ErrMachineRevoked) {
			t.Errorf("create %v: %v", create, err)
		}
	}
	if err := s.TouchMachine(ctx, m.ID, now, "v1.0.0"); err != nil {
		t.Errorf("touch: %v", err)
	}
	if records, err := s.ActiveSessions(ctx); err != nil || len(records) != 0 {
		t.Errorf("%d %v", len(records), err)
	}
}

func TestDeleteMachineWithManySessions(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "busy")
	const sessions = 5000
	for _, q := range []string{
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ` + strconv.Itoa(sessions) + `)
			INSERT INTO sessions (machine_id, harness, harness_session_id, cwd, project, branch, model, state,
				state_since, started_at, last_client_at, main_client_at, last_event_at, last_change_at, ended_at,
				tools, finished_tools, turn_end_client_at, turn_ended, waits, tool_calls, calls_since_plan,
				background_tasks, reminded, blocked_this_turn)
			SELECT ` + strconv.FormatInt(m.ID, 10) + `, 'claude', 'bulk-' || i, '/src', 'x', '', '', 'ended',
				0, 0, 0, 0, 0, 0, 1, '[]', '[]', 0, 0, '[]', 0, 0, 0, 0, 0 FROM n`,
		`INSERT INTO plans (session_id, number, goal, reason, revision, status, created_at, archived_at, last_item,
			rearmed) SELECT id, 1, 'g', '', 1, 'current', 0, 0, 1, 0 FROM sessions`,
		`INSERT INTO items (session_id, plan_number, num, position, item_id, text, status, note, created_at,
			changed_at, status_at, started_at, finished_at)
			SELECT id, 1, 1, 0, '1', 't', 'done', '', 0, 0, 0, 0, 0 FROM sessions`,
		`INSERT INTO events (session_id, at, kind, data) SELECT id, 0, 'k', '{}' FROM sessions`,
	} {
		if _, err := s.write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	ids, err := s.DeleteMachine(ctx, m.ID)
	if err != nil || len(ids) != sessions {
		t.Fatalf("%d %v", len(ids), err)
	}
	// Generous for the race detector; a cascade without an index takes minutes.
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v", took)
	}
}
