package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"fleetwork/internal/domain"
)

// Limits of the store.
const (
	MaxOpenSessions  = 200 // per machine
	maxHistoryPage   = 200
	defaultPage      = 50
	detailEvents     = 200
	eventsPerSession = 1000
	// maxArchivedPlans bounds the earlier plans kept of a session; each may
	// hold a hundred items.
	maxArchivedPlans = 20
)

// Queries of the write path, each served by an index.
const (
	countOpenSessions = "SELECT count(*) FROM sessions WHERE machine_id = ? AND state != 'ended'"
	nextEndSeq        = "UPDATE sessions SET end_seq = (SELECT max(end_seq) + 1 FROM sessions) WHERE id = ?"
	// The items of a plan go with it.
	trimPlans = `DELETE FROM plans WHERE session_id = ? AND status = 'archived' AND number <=
		(SELECT number FROM plans WHERE session_id = ? AND status = 'archived' ORDER BY number DESC LIMIT 1 OFFSET ?)`
	trimEvents = `DELETE FROM events WHERE session_id = ? AND id <=
		(SELECT id FROM events WHERE session_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?)`
)

const sessionColumns = `s.id, s.machine_id, s.harness, s.harness_session_id, s.cwd, s.project, s.branch, s.model,
	s.state, s.state_since, s.started_at, s.last_client_at, s.last_event_at, s.last_change_at, s.ended_at,
	s.tools, s.finished_tools, s.turn_end_client_at, s.turn_ended, s.waits,
	s.tool_calls, s.calls_since_plan, s.background_tasks, s.reminded, s.blocked_this_turn,
	s.main_client_at, s.began_client_at, s.prompt_id, s.command, s.command_prompt, s.plan_mode, s.turn_done, s.lost_work,
	s.end_seq, m.name`

const fromSessions = ` FROM sessions s JOIN machines m ON m.id = s.machine_id `

// WithSession loads one session of a machine, lets fn change it and saves it
// with the returned changes, all in one write transaction. With create, a
// missing session is passed to fn empty. fn must not write to the store. When
// fn fails nothing is saved. The session's ID is returned. A context from
// WithKey also needs that key to still be the machine's.
func (s *Store) WithSession(
	ctx context.Context, machineID int64, harness, harnessSessionID string, create bool,
	fn func(*domain.Session) ([]domain.Change, error),
) (int64, error) {
	var id int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var revokedAt int64
		var keyHash []byte
		err := tx.QueryRowContext(ctx, "SELECT revoked_at, key_hash FROM machines WHERE id = ?", machineID).
			Scan(&revokedAt, &keyHash)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// Deleted since its key was checked.
			return ErrMachineRevoked
		case err != nil:
			return err
		case revokedAt != 0 || !keyStillCurrent(ctx, keyHash):
			return ErrMachineRevoked
		}

		records, err := loadSessions(ctx, tx,
			"WHERE s.machine_id = ? AND s.harness = ? AND s.harness_session_id = ?", machineID, harness, harnessSessionID)
		if err != nil {
			return err
		}
		sess := domain.Session{MachineID: machineID, Harness: harness, HarnessSessionID: harnessSessionID}
		wasOpen := false
		if len(records) > 0 {
			sess = records[0].Session
			wasOpen = sess.State != domain.StateEnded
		} else if !create {
			return ErrUnknownSession
		} else if err := checkLimit(ctx, tx, machineID); err != nil {
			return err
		}

		changes, err := fn(&sess)
		if err != nil {
			return err
		}
		if len(records) > 0 && !wasOpen && sess.State != domain.StateEnded {
			if err := checkLimit(ctx, tx, machineID); err != nil {
				return err
			}
		}
		if err := save(ctx, tx, &sess, changes); err != nil {
			return fmt.Errorf("save session: %w", err)
		}
		id = sess.ID

		return nil
	})
	if err != nil {
		return 0, err
	}

	return id, nil
}

type keyContext struct{}

// WithKey records the hash of the key that authenticated a request, so that
// WithSession refuses to write once that key has been replaced.
func WithKey(ctx context.Context, hash [32]byte) context.Context {
	return context.WithValue(ctx, keyContext{}, hash)
}

func keyStillCurrent(ctx context.Context, stored []byte) bool {
	hash, ok := ctx.Value(keyContext{}).([32]byte)

	return !ok || bytes.Equal(hash[:], stored)
}

func checkLimit(ctx context.Context, tx *sql.Tx, machineID int64) error {
	var open int
	err := tx.QueryRowContext(ctx, countOpenSessions, machineID).Scan(&open)
	if err == nil && open >= MaxOpenSessions {
		err = ErrTooManySessions
	}

	return err
}

// loadSessions reads sessions with their current plan and sub-agents.
func loadSessions(ctx context.Context, tx *sql.Tx, clause string, args ...any) ([]SessionRecord, error) {
	var out []SessionRecord
	err := query(ctx, tx, func(rows *sql.Rows) error {
		var r SessionRecord
		var stateSince, started, lastClient, mainClient, lastEvent, lastChange, ended, turnEnd, began int64
		var tools, finished, waits string
		if err := rows.Scan(&r.ID, &r.MachineID, &r.Harness, &r.HarnessSessionID, &r.CWD, &r.Project, &r.Branch, &r.Model,
			&r.State, &stateSince, &started, &lastClient, &lastEvent, &lastChange, &ended,
			&tools, &finished, &turnEnd, &r.TurnEnded, &waits,
			&r.ToolCalls, &r.CallsSincePlan, &r.BackgroundTasks, &r.Reminded, &r.BlockedThisTurn,
			&mainClient, &began, &r.PromptID, &r.Command, &r.CommandPrompt, &r.PlanMode, &r.TurnDone, &r.LostWork,
			&r.HistorySeq, &r.MachineName); err != nil {
			return err
		}
		r.StateSince, r.StartedAt, r.LastClientAt = timeOf(stateSince), timeOf(started), timeOf(lastClient)
		r.LastEventAt, r.LastChangeAt, r.EndedAt = timeOf(lastEvent), timeOf(lastChange), optionalTime(ended)
		r.TurnEndClientAt, r.MainClientAt = timeOf(turnEnd), timeOf(mainClient)
		r.BeganClientAt = timeOf(began)
		if err := json.Unmarshal([]byte(tools), &r.Tools); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(finished), &r.FinishedTools); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(waits), &r.Waits); err != nil {
			return err
		}
		out = append(out, r)

		return nil
	}, "SELECT "+sessionColumns+fromSessions+clause, args...)
	if err != nil {
		return nil, err
	}
	if err := loadParts(ctx, tx, out); err != nil {
		return nil, err
	}

	return out, nil
}

// loadParts adds the current plans and the sub-agents to the sessions, each
// kind with one query for all of them: lists are read while others wait.
func loadParts(ctx context.Context, tx *sql.Tx, records []SessionRecord) error {
	if len(records) == 0 {
		return nil
	}
	ids := make([]int64, len(records))
	for i := range records {
		ids[i] = records[i].ID
	}
	plans, err := loadPlans(ctx, tx, ids, domain.PlanCurrent)
	if err != nil {
		return err
	}
	subagents, err := loadSubagents(ctx, tx, ids)
	if err != nil {
		return err
	}
	for i := range records {
		if p := plans[records[i].ID]; len(p) > 0 {
			records[i].Plan = &p[0]
		}
		records[i].Subagents = subagents[records[i].ID]
	}

	return nil
}

// loadPlans reads the plans of the sessions, newest first; status "" means all.
func loadPlans(
	ctx context.Context, tx *sql.Tx, sessionIDs []int64, status domain.PlanStatus,
) (map[int64][]domain.Plan, error) {
	ids, err := json.Marshal(sessionIDs)
	if err != nil {
		return nil, err
	}
	type key struct {
		session int64
		plan    int
	}
	plans := map[int64][]domain.Plan{}
	items := map[key][]domain.Item{}
	err = query(ctx, tx, func(rows *sql.Rows) error {
		var session int64
		var p domain.Plan
		var created, archived int64
		if err := rows.Scan(&session, &p.ID, &p.Goal, &p.Reason, &p.Revision, &p.Status, &created, &archived,
			&p.LastItem, &p.Rearmed); err != nil {
			return err
		}
		p.CreatedAt, p.ArchivedAt = timeOf(created), optionalTime(archived)
		plans[session] = append(plans[session], p)

		return nil
	}, `SELECT session_id, number, goal, reason, revision, status, created_at, archived_at, last_item, rearmed FROM plans WHERE session_id IN (SELECT value FROM json_each(?)) AND (? = '' OR status = ?)
		ORDER BY session_id, number DESC`, string(ids), status, status)
	if err != nil {
		return nil, err
	}
	err = query(ctx, tx, func(rows *sql.Rows) error {
		var k key
		var it domain.Item
		var created, changed, statusAt, started, finished int64
		if err := rows.Scan(&k.session, &k.plan, &it.Num, &it.ID, &it.Text, &it.Status, &it.Note,
			&created, &changed, &statusAt, &started, &finished, &it.Kind); err != nil {
			return err
		}
		it.CreatedAt, it.ChangedAt, it.StatusAt = timeOf(created), timeOf(changed), timeOf(statusAt)
		it.StartedAt, it.FinishedAt = optionalTime(started), optionalTime(finished)
		items[k] = append(items[k], it)

		return nil
	}, `SELECT i.session_id, i.plan_number, i.num, i.item_id, i.text, i.status, i.note, i.created_at, i.changed_at,
		i.status_at, i.started_at, i.finished_at, i.kind FROM plans p
		JOIN items i ON i.session_id = p.session_id AND i.plan_number = p.number
		WHERE p.session_id IN (SELECT value FROM json_each(?)) AND (? = '' OR p.status = ?)
		ORDER BY i.session_id, i.plan_number, i.position`, string(ids), status, status)
	if err != nil {
		return nil, err
	}
	for session, list := range plans {
		for i := range list {
			list[i].Items = items[key{session, list[i].ID}]
		}
	}

	return plans, nil
}

func loadSubagents(ctx context.Context, tx *sql.Tx, sessionIDs []int64) (map[int64][]domain.Subagent, error) {
	ids, err := json.Marshal(sessionIDs)
	if err != nil {
		return nil, err
	}
	out := map[int64][]domain.Subagent{}
	err = query(ctx, tx, func(rows *sql.Rows) error {
		var session int64
		var a domain.Subagent
		var started, lastEvent, ended, endedClient, lastClient int64
		if err := rows.Scan(&session, &a.ID, &a.Type, &started, &lastEvent, &ended, &endedClient, &lastClient,
			&a.Listed); err != nil {
			return err
		}
		a.StartedAt, a.LastEventAt = timeOf(started), timeOf(lastEvent)
		a.EndedAt, a.EndedClientAt, a.LastClientAt = optionalTime(ended), timeOf(endedClient), timeOf(lastClient)
		out[session] = append(out[session], a)

		return nil
	}, `SELECT session_id, agent_id, type, started_at, last_event_at, ended_at, ended_client_at, last_client_at, listed
		FROM subagents WHERE session_id IN (SELECT value FROM json_each(?)) ORDER BY session_id, position`, string(ids))

	return out, err
}

// save writes the session and sets its ID.
func save(ctx context.Context, tx *sql.Tx, s *domain.Session, changes []domain.Change) error {
	tools, err := json.Marshal(s.Tools)
	if err != nil {
		return err
	}
	finished, err := json.Marshal(s.FinishedTools)
	if err != nil {
		return err
	}
	waits, err := json.Marshal(s.Waits)
	if err != nil {
		return err
	}
	values := []any{
		s.CWD, s.Project, s.Branch, s.Model, s.State, nanos(s.StateSince), nanos(s.StartedAt), nanos(s.LastClientAt),
		nanos(s.LastEventAt), nanos(s.LastChangeAt), nanosOf(s.EndedAt), string(tools), string(finished),
		nanos(s.TurnEndClientAt), s.TurnEnded, string(waits), s.ToolCalls, s.CallsSincePlan, s.BackgroundTasks,
		s.Reminded, s.BlockedThisTurn, nanos(s.MainClientAt),
		nanos(s.BeganClientAt), s.PromptID, s.Command, s.CommandPrompt, s.PlanMode, s.TurnDone, s.LostWork,
	}
	// end_seq numbers sessions in the order they end and keys the history.
	var previous domain.State
	if s.ID != 0 {
		if err := tx.QueryRowContext(ctx, "SELECT state FROM sessions WHERE id = ?", s.ID).Scan(&previous); err != nil {
			return err
		}
	} else {
		res, err := tx.ExecContext(ctx, `INSERT INTO sessions (machine_id, harness, harness_session_id,
			cwd, project, branch, model, state, state_since, started_at, last_client_at, last_event_at, last_change_at,
			ended_at, tools, finished_tools, turn_end_client_at, turn_ended, waits, tool_calls, calls_since_plan,
			background_tasks, reminded, blocked_this_turn, main_client_at, began_client_at, prompt_id, command,
			command_prompt, plan_mode, turn_done, lost_work)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append([]any{s.MachineID, s.Harness, s.HarnessSessionID}, values...)...)
		if err != nil {
			return err
		}
		if s.ID, err = res.LastInsertId(); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET cwd = ?, project = ?, branch = ?, model = ?, state = ?,
		state_since = ?, started_at = ?, last_client_at = ?, last_event_at = ?, last_change_at = ?, ended_at = ?,
		tools = ?, finished_tools = ?, turn_end_client_at = ?, turn_ended = ?, waits = ?, tool_calls = ?,
		calls_since_plan = ?, background_tasks = ?, reminded = ?, blocked_this_turn = ?, main_client_at = ?,
		began_client_at = ?, prompt_id = ?, command = ?, command_prompt = ?, plan_mode = ?, turn_done = ?, lost_work = ?
		WHERE id = ?`,
		append(values, s.ID)...); err != nil {
		return err
	}
	if s.State == domain.StateEnded && previous != domain.StateEnded {
		if _, err := tx.ExecContext(ctx, nextEndSeq, s.ID); err != nil {
			return err
		}
	}

	for _, p := range s.Archived {
		if err := savePlan(ctx, tx, s.ID, p); err != nil {
			return err
		}
	}
	if len(s.Archived) > 0 {
		if _, err := tx.ExecContext(ctx, trimPlans, s.ID, s.ID, maxArchivedPlans); err != nil {
			return err
		}
	}
	s.Archived = nil
	if s.Plan != nil {
		if err := savePlan(ctx, tx, s.ID, s.Plan); err != nil {
			return err
		}
	}
	if err := saveSubagents(ctx, tx, s.ID, s.Subagents); err != nil {
		return err
	}

	return saveEvents(ctx, tx, s.ID, changes)
}

func savePlan(ctx context.Context, tx *sql.Tx, sessionID int64, p *domain.Plan) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO plans (session_id, number, goal, reason, revision, status,
		created_at, archived_at, last_item, rearmed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (session_id, number) DO UPDATE SET goal = excluded.goal, reason = excluded.reason,
		revision = excluded.revision, status = excluded.status, archived_at = excluded.archived_at,
		last_item = excluded.last_item, rearmed = excluded.rearmed`,
		sessionID, p.ID, p.Goal, p.Reason, p.Revision, p.Status,
		nanos(p.CreatedAt), nanosOf(p.ArchivedAt), p.LastItem, p.Rearmed); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM items WHERE session_id = ? AND plan_number = ?", sessionID, p.ID); err != nil {
		return err
	}
	for i, it := range p.Items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO items (session_id, plan_number, num, position, item_id, text,
			status, note, created_at, changed_at, status_at, started_at, finished_at, kind)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessionID, p.ID, it.Num, i, it.ID, it.Text, it.Status, it.Note, nanos(it.CreatedAt), nanos(it.ChangedAt),
			nanos(it.StatusAt), nanosOf(it.StartedAt), nanosOf(it.FinishedAt),
			it.Kind); err != nil {
			return err
		}
	}

	return nil
}

func saveSubagents(ctx context.Context, tx *sql.Tx, sessionID int64, subagents []domain.Subagent) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM subagents WHERE session_id = ?", sessionID); err != nil {
		return err
	}
	for i, a := range subagents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO subagents (session_id, position, agent_id, type, started_at,
			last_event_at, ended_at, ended_client_at, last_client_at, listed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessionID, i, a.ID, a.Type, nanos(a.StartedAt), nanos(a.LastEventAt), nanosOf(a.EndedAt),
			nanos(a.EndedClientAt), nanos(a.LastClientAt), a.Listed); err != nil {
			return err
		}
	}

	return nil
}

func saveEvents(ctx context.Context, tx *sql.Tx, sessionID int64, changes []domain.Change) error {
	if len(changes) == 0 {
		return nil
	}
	for _, c := range changes {
		data, err := json.Marshal(c.Data)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO events (session_id, at, kind, data) VALUES (?, ?, ?, ?)",
			sessionID, nanos(c.At), c.Kind, string(data)); err != nil {
			return err
		}
	}
	// Keep the timeline of a very long session bounded.
	_, err := tx.ExecContext(ctx, trimEvents, sessionID, sessionID, eventsPerSession)

	return err
}

// ActiveSessions returns every session that has not ended.
func (s *Store) ActiveSessions(ctx context.Context) ([]SessionRecord, error) {
	var out []SessionRecord
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		out, err = loadSessions(ctx, tx, "WHERE s.state != ? ORDER BY s.id", domain.StateEnded)

		return err
	})

	return out, err
}

// History returns ended sessions, the latest first. before is 0 for the first
// page and then the HistorySeq of the last record of the previous one.
func (s *Store) History(ctx context.Context, before int64, limit int) ([]SessionRecord, error) {
	if limit <= 0 {
		limit = defaultPage
	}
	limit = min(limit, maxHistoryPage)
	var out []SessionRecord
	err := s.view(ctx, func(tx *sql.Tx) (err error) {
		out, err = loadSessions(ctx, tx, "WHERE s.state = ? AND (? <= 0 OR s.end_seq < ?) ORDER BY s.end_seq DESC LIMIT ?",
			domain.StateEnded, before, before, limit)

		return err
	})

	return out, err
}

// Session returns one session with all plans and its latest events.
func (s *Store) Session(ctx context.Context, id int64) (SessionDetail, error) {
	var out SessionDetail
	err := s.view(ctx, func(tx *sql.Tx) error {
		records, err := loadSessions(ctx, tx, "WHERE s.id = ?", id)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return ErrNotFound
		}
		out.SessionRecord = records[0]
		plans, err := loadPlans(ctx, tx, []int64{id}, "")
		if err != nil {
			return err
		}
		out.Plans = plans[id]

		return query(ctx, tx, func(rows *sql.Rows) error {
			var e domain.Event
			var at int64
			var data string
			if err := rows.Scan(&e.ID, &at, &e.Kind, &data); err != nil {
				return err
			}
			e.At = timeOf(at)
			if err := json.Unmarshal([]byte(data), &e.Data); err != nil {
				return err
			}
			out.Events = append(out.Events, e)

			return nil
		}, "SELECT id, at, kind, data FROM events WHERE session_id = ? ORDER BY id DESC LIMIT ?", id, detailEvents)
	})

	return out, err
}

// DeleteEndedBefore removes sessions that ended before t, with all they own,
// and returns their IDs.
func (s *Store) DeleteEndedBefore(ctx context.Context, t time.Time) ([]int64, error) {
	var ids []int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		return query(ctx, tx, func(rows *sql.Rows) error {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)

			return nil
		}, "DELETE FROM sessions WHERE state = ? AND ended_at < ? RETURNING id", domain.StateEnded, nanos(t))
	})
	if err != nil {
		return nil, err
	}

	return ids, nil
}
