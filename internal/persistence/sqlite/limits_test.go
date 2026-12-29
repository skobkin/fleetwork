package sqlite

import (
	"database/sql"
	"strings"
	"testing"

	"fleetwork/internal/domain"
)

func TestTimelineIsBounded(t *testing.T) {
	s := openStore(t, t.TempDir()+"/f.db")
	m := machine(t, s, "dev")
	changes := make([]domain.Change, eventsPerSession+5)
	for i := range changes {
		changes[i] = domain.Change{Kind: domain.ChangeReminded, At: now}
	}
	_, err := s.WithSession(t.Context(), m.ID, "claude", "s1", true,
		func(sess *domain.Session) ([]domain.Change, error) {
			sess.State, sess.StartedAt = domain.StateIdle, now

			return changes, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	var n, oldest int
	err = s.read.QueryRowContext(t.Context(), "SELECT count(*), min(id) FROM events").Scan(&n, &oldest)
	if err != nil || n != eventsPerSession || oldest != 6 {
		t.Errorf("%d events from %d, %v", n, oldest, err)
	}
}

// The queries on the write path must not read more rows the fuller the database
// gets.
func TestWritePathUsesIndexes(t *testing.T) {
	s := openStore(t, t.TempDir()+"/f.db")
	for _, c := range []struct {
		query, index string
		args         []any
	}{
		{countOpenSessions, "sessions_open", []any{1}},
		{nextEndSeq, "sessions_history", []any{1}},
		{trimPlans, "sqlite_autoindex_plans_1", []any{1, 1, maxArchivedPlans}},
		{trimEvents, "events_session", []any{1, 1, eventsPerSession}},
		// What deleting a plan or a session takes with it.
		{"DELETE FROM items WHERE session_id = ? AND plan_number = ?", "sqlite_autoindex_items_1", []any{1, 1}},
		{"DELETE FROM sessions WHERE id = ?", "", []any{1}},
	} {
		var steps []string
		err := s.view(t.Context(), func(tx *sql.Tx) error {
			return query(t.Context(), tx, func(rows *sql.Rows) error {
				var id, parent, unused int
				var detail string
				err := rows.Scan(&id, &parent, &unused, &detail)
				steps = append(steps, detail)

				return err
			}, "EXPLAIN QUERY PLAN "+c.query, c.args...)
		})
		plan := strings.Join(steps, "; ")
		t.Logf("%q: %s", c.query, plan)
		if err != nil || !strings.Contains(plan, c.index) || strings.Contains(plan, "SCAN ") {
			t.Errorf("%s: %q %v", c.query, plan, err)
		}
	}
}
