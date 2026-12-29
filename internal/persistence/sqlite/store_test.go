package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
)

var (
	ctx = context.Background()
	now = time.Date(2026, 12, 29, 10, 0, 0, 123456789, time.UTC)
)

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	return s
}

func newStore(t *testing.T) *Store {
	t.Helper()

	return openStore(t, filepath.Join(t.TempDir(), "data", "fleet work?#.db"))
}

func machine(t *testing.T, s *Store, name string) domain.Machine {
	t.Helper()
	m, err := s.CreateMachine(ctx, name, "p"+name, [32]byte{1}, now)
	if err != nil {
		t.Fatal(err)
	}

	return m
}

func event(name string, at time.Time) hookproto.Event {
	return hookproto.Event{V: 1, Harness: "claude", Event: name, At: at, SessionID: "s1", CWD: "/src/x", Project: "x"}
}

// send applies an event the way the service does.
func send(t *testing.T, s *Store, machineID int64, hsid string, e hookproto.Event) int64 {
	t.Helper()
	id, err := s.WithSession(ctx, machineID, "claude", hsid, true, func(sess *domain.Session) ([]domain.Change, error) {
		_, changes := domain.ApplyEvent(sess, e, e.At)

		return changes, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func load(t *testing.T, s *Store, machineID int64, hsid string) domain.Session {
	t.Helper()
	var out domain.Session
	_, err := s.WithSession(ctx, machineID, "claude", hsid, false, func(sess *domain.Session) ([]domain.Change, error) {
		out = *sess

		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// rich builds a session that uses every stored field.
func rich(t *testing.T, s *Store, machineID int64) (int64, domain.Session) {
	t.Helper()
	var want domain.Session
	id, err := s.WithSession(ctx, machineID, "claude", "s1", true, func(sess *domain.Session) ([]domain.Change, error) {
		var changes []domain.Change
		at := now
		apply := func(name string, edit func(*hookproto.Event)) {
			at = at.Add(time.Second)
			e := event(name, at)
			e.Branch, e.Model = "main", "m1"
			if edit != nil {
				edit(&e)
			}
			_, c := domain.ApplyEvent(sess, e, at)
			changes = append(changes, c...)
		}
		plan := func(res domain.PlanResult, err error) {
			if err != nil {
				t.Fatal(err)
			}
			changes = append(changes, res.Changes...)
		}
		apply(hookproto.EventSessionStart, nil)
		plan(domain.SetPlan(sess, domain.SetPlanInput{Goal: "first", Items: []domain.SetItem{{Text: "a"}}}, at))
		plan(domain.SetPlan(sess, domain.SetPlanInput{Goal: "second", Reason: "why", Items: []domain.SetItem{{Text: "b"}, {Text: "c"}}}, at))
		note := "n1\nn2"
		plan(domain.UpdatePlan(sess, domain.UpdatePlanInput{Updates: []domain.ItemUpdate{
			{ID: "p2.1", Status: "in_progress", Note: &note}, {ID: "p2.2", Status: "done"},
		}}, at.Add(time.Second)))
		apply(hookproto.EventUserPromptSubmit, nil)
		apply(hookproto.EventSubagentStart, func(e *hookproto.Event) { e.AgentID, e.AgentType = "a1", "explore" })
		apply(hookproto.EventSubagentStart, func(e *hookproto.Event) { e.AgentID = "a2" })
		apply(hookproto.EventSubagentStop, func(e *hookproto.Event) { e.AgentID = "a2" })
		apply(hookproto.EventPostToolUse, func(e *hookproto.Event) { e.Tool, e.ToolUseID = "Read", "t0" })
		apply(hookproto.EventPreToolUse, func(e *hookproto.Event) { e.Tool, e.ToolUseID = "Bash", "t1" })
		apply(hookproto.EventStop, func(e *hookproto.Event) { e.BackgroundTasks = 2 })
		apply(hookproto.EventPermissionRequest, func(e *hookproto.Event) { e.AgentID, e.Tool = "a1", "Bash" })
		sess.Reminded = true
		sess.PromptID, sess.Command, sess.CommandPrompt = "p1", "review", "p0"
		sess.PlanMode, sess.TurnDone, sess.LostWork = true, true, true
		sess.Subagents[0].Listed = true
		sess.Plan.Items[0].Kind = domain.KindCode
		want = *sess
		want.Plan = &domain.Plan{}
		*want.Plan = *sess.Plan
		want.Archived = nil

		return changes, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want.ID = id

	return id, want
}

func TestSessionRoundTrip(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "dev")
	id, want := rich(t, s, m.ID)

	got := load(t, s, m.ID, "s1")
	if got.BeganClientAt.IsZero() {
		t.Error("the time of the last prompt was not saved")
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, want)
		t.Errorf("plan: %+v\nwant: %+v", got.Plan, want.Plan)
	}

	active, err := s.ActiveSessions(ctx)
	if err != nil || len(active) != 1 || active[0].MachineName != "dev" || !reflect.DeepEqual(active[0].Session, want) {
		t.Fatalf("active: %v %+v", err, active)
	}
	detail, err := s.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Plans) != 2 || detail.Plans[0].ID != 2 || detail.Plans[1].Status != domain.PlanArchived ||
		detail.Plans[1].Items[0].Status != domain.ItemCancelled || detail.Plans[1].ArchivedAt == nil {
		t.Errorf("plans: %+v", detail.Plans)
	}
	if n := len(detail.Events); n < 5 || detail.Events[0].ID < detail.Events[n-1].ID ||
		detail.Events[n-1].Kind != domain.ChangeSessionStarted || detail.Events[n-1].At.IsZero() {
		t.Errorf("events: %+v", detail.Events)
	}
	if _, err := s.Session(ctx, id+1); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestSessionsBelongToTheirMachine(t *testing.T) {
	s := newStore(t)
	a, b := machine(t, s, "a"), machine(t, s, "b")
	idA := send(t, s, a.ID, "same", event(hookproto.EventUserPromptSubmit, now))
	_, err := s.WithSession(ctx, b.ID, "claude", "same", false, func(*domain.Session) ([]domain.Change, error) {
		t.Error("called for another machine's session")

		return nil, nil
	})
	if !errors.Is(err, ErrUnknownSession) {
		t.Errorf("err = %v", err)
	}
	idB := send(t, s, b.ID, "same", event(hookproto.EventSessionEnd, now))
	if idA == idB || load(t, s, a.ID, "same").State != domain.StateWorking {
		t.Errorf("sessions %d %d are not separate", idA, idB)
	}
	// Harnesses are separate too.
	if _, err := s.WithSession(ctx, a.ID, "codex", "same", false, nil); !errors.Is(err, ErrUnknownSession) {
		t.Errorf("err = %v", err)
	}
	// A missing machine has been deleted, which counts as revoked.
	if _, err := s.WithSession(ctx, 999, "claude", "x", true, nil); !errors.Is(err, ErrMachineRevoked) {
		t.Errorf("unknown machine: %v", err)
	}
}

func TestFailedCallChangesNothing(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "dev")
	boom := errors.New("boom")
	_, err := s.WithSession(ctx, m.ID, "claude", "s1", true, func(sess *domain.Session) ([]domain.Change, error) {
		domain.ApplyEvent(sess, event(hookproto.EventUserPromptSubmit, now), now)

		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got, err := s.ActiveSessions(ctx); err != nil || len(got) != 0 {
		t.Errorf("saved anyway: %v %v", got, err)
	}
}

func TestOpenSessionLimit(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "dev")
	for i := range MaxOpenSessions {
		send(t, s, m.ID, fmt.Sprint("s", i), event(hookproto.EventSessionStart, now))
	}
	create := func(hsid string) error {
		_, err := s.WithSession(ctx, m.ID, "claude", hsid, true, func(sess *domain.Session) ([]domain.Change, error) {
			_, changes := domain.ApplyEvent(sess, event(hookproto.EventUserPromptSubmit, now.Add(time.Minute)), now)

			return changes, nil
		})

		return err
	}
	if err := create("one-more"); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("201st: %v", err)
	}
	// Existing sessions keep working, and an ended one frees its place.
	send(t, s, m.ID, "s0", event(hookproto.EventSessionEnd, now.Add(time.Second)))
	if err := create("one-more"); err != nil {
		t.Fatal(err)
	}
	// Reopening would exceed the limit again.
	if err := create("s0"); !errors.Is(err, ErrTooManySessions) {
		t.Errorf("reopen: %v", err)
	}
}

func TestMachinesAndKeys(t *testing.T) {
	s := newStore(t)
	m, err := s.CreateMachine(ctx, "  dev box  ", "aaaaaaaa", [32]byte{7}, now)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "dev box" || m.KeyPrefix != "aaaaaaaa" || !m.CreatedAt.Equal(now) || m.RevokedAt != nil {
		t.Errorf("machine: %+v", m)
	}
	if _, err := s.CreateMachine(ctx, "DEV BOX", "bbbbbbbb", [32]byte{8}, now); !errors.Is(err, ErrMachineExists) {
		t.Errorf("duplicate: %v", err)
	}
	for _, name := range []string{"", "  ", "a\nb", "a\u202eb", "a\u200bb", strings.Repeat("x", 101)} {
		if _, err := s.CreateMachine(ctx, name, "cccccccc", [32]byte{9}, now); !errors.Is(err, ErrInvalidName) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	key, err := s.MachineByKeyPrefix(ctx, "aaaaaaaa")
	if err != nil || key.ID != m.ID || key.Hash != [32]byte{7} {
		t.Fatalf("lookup: %+v %v", key, err)
	}
	// Every request looks the key up, so it reads nothing else.
	if key.Name != "" || key.KeyPrefix != "aaaaaaaa" || !key.CreatedAt.IsZero() {
		t.Errorf("lookup reads too much: %+v", key.Machine)
	}
	if _, err := s.MachineByKeyPrefix(ctx, "zzzzzzzz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown prefix: %v", err)
	}
	if err := s.TouchMachine(ctx, m.ID, now.Add(time.Hour), "v1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchMachine(ctx, m.ID, now.Add(2*time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	send(t, s, m.ID, "s1", event(hookproto.EventUserPromptSubmit, now))

	replaced, err := s.ReplaceKey(ctx, m.ID, "dddddddd", [32]byte{10}, now)
	if err != nil {
		t.Fatal(err)
	}
	if replaced.KeyPrefix != "dddddddd" || replaced.OpenSessions != 1 || replaced.ClientVersion != "v1.2.3" ||
		!replaced.LastUsedAt.Equal(now.Add(2*time.Hour)) {
		t.Errorf("replaced: %+v", replaced)
	}
	if _, err := s.MachineByKeyPrefix(ctx, "aaaaaaaa"); !errors.Is(err, ErrNotFound) {
		t.Errorf("old key: %v", err)
	}
	for _, err := range []error{
		second(s.ReplaceKey(ctx, 999, "eeeeeeee", [32]byte{}, now)), second(s.RevokeKey(ctx, 999, now)),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown machine: %v", err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	s := openStore(t, path)
	m, other := machine(t, s, "dev"), machine(t, s, "other")
	start := event(hookproto.EventSubagentStart, now)
	start.AgentID = "a1"
	id := send(t, s, m.ID, "s1", start)
	send(t, s, m.ID, "s1", func() hookproto.Event {
		e := event(hookproto.EventPreToolUse, now)
		e.Tool, e.ToolUseID = "Bash", "t1"

		return e
	}())
	kept := send(t, s, other.ID, "s2", event(hookproto.EventUserPromptSubmit, now))

	admin := openStore(t, path)
	ended, err := admin.RevokeKey(ctx, m.ID, now.Add(time.Minute))
	if err != nil || !slices.Equal(ended, []int64{id}) {
		t.Fatalf("revoke: %v %v", ended, err)
	}
	// The running server sees it at once.
	if _, err := s.MachineByKeyPrefix(ctx, m.KeyPrefix); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoked key still found: %v", err)
	}
	if _, err := s.WithSession(ctx, m.ID, "claude", "s1", true, nil); !errors.Is(err, ErrMachineRevoked) {
		t.Errorf("revoked machine: %v", err)
	}
	d, err := s.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != domain.StateEnded || d.EndedAt == nil || len(d.Tools) != 0 || d.Subagents[0].EndedAt == nil ||
		d.Events[0].Kind != domain.ChangeState {
		t.Errorf("session: %+v", d.Session)
	}
	active, err := s.ActiveSessions(ctx)
	if err != nil || len(active) != 1 || active[0].ID != kept {
		t.Errorf("active: %v %v", active, err)
	}
	machines, err := s.Machines(ctx)
	if err != nil || len(machines) != 2 || machines[0].KeyPrefix != "" || machines[0].RevokedAt == nil ||
		machines[0].OpenSessions != 0 || machines[1].OpenSessions != 1 {
		t.Errorf("machines: %+v %v", machines, err)
	}
	// A new key brings the machine back with its history.
	if m, err = s.ReplaceKey(ctx, m.ID, "newkey22", [32]byte{2}, now); err != nil || m.RevokedAt != nil {
		t.Fatalf("replace: %+v %v", m, err)
	}
	if send(t, s, m.ID, "s1", event(hookproto.EventUserPromptSubmit, now.Add(time.Hour))) != id {
		t.Error("session lost")
	}
}

func TestHistoryAndRetention(t *testing.T) {
	s := newStore(t)
	m := machine(t, s, "dev")
	const total = 7
	var ids []int64
	for i := range total {
		hsid := fmt.Sprint("s", i)
		var id int64
		if i == 0 {
			id, _ = rich(t, s, m.ID)
			hsid = "s1"
		} else {
			id = send(t, s, m.ID, "h"+hsid, event(hookproto.EventSessionStart, now))
			hsid = "h" + hsid
		}
		// Several end at the same instant, as after a sweep.
		send(t, s, m.ID, hsid, event(hookproto.EventSessionEnd, now.Add(time.Hour)))
		ids = append(ids, id)
	}
	send(t, s, m.ID, "open", event(hookproto.EventUserPromptSubmit, now))

	var seen []int64
	before := int64(0)
	for range total {
		page, err := s.History(ctx, before, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			seen = append(seen, r.ID)
		}
		before = page[len(page)-1].HistorySeq
	}
	want := slices.Clone(ids)
	slices.Reverse(want)
	if !slices.Equal(seen, want) {
		t.Errorf("history = %v, want %v", seen, want)
	}

	if removed, err := s.DeleteEndedBefore(ctx, now.Add(time.Hour)); err != nil || len(removed) != 0 {
		t.Fatalf("too early: %v %v", removed, err)
	}
	removed, err := s.DeleteEndedBefore(ctx, now.Add(2*time.Hour))
	slices.Sort(removed)
	if err != nil || !slices.Equal(removed, ids) {
		t.Fatalf("removed: %v %v", removed, err)
	}
	for _, table := range []string{"plans", "items", "subagents"} {
		var n int
		if err := s.read.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d rows left, %v", table, n, err)
		}
	}
	var n int
	if err := s.read.QueryRowContext(ctx, "SELECT count(DISTINCT session_id) FROM events").Scan(&n); err != nil || n != 1 {
		t.Errorf("events of %d sessions left, %v", n, err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	s := openStore(t, path)
	m := machine(t, s, "dev")
	_, want := rich(t, s, m.ID)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, path)
	if got := load(t, s, m.ID, "s1"); !reflect.DeepEqual(got, want) {
		t.Errorf("after reopening: %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info.Mode(), err)
	}
}

// A database of 0.1.0 has only the first migration.
func TestUpgradeKeepsSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	script, err := migrations.ReadFile("migrations/0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		string(script),
		"PRAGMA user_version = 1",
		"INSERT INTO machines (name, created_at) VALUES ('dev', 1)",
		`INSERT INTO sessions (machine_id, harness, harness_session_id, cwd, project, branch, model, state,
			state_since, started_at, last_client_at, main_client_at, last_event_at, last_change_at, ended_at, tools,
			finished_tools, turn_end_client_at, turn_ended, waits, tool_calls, calls_since_plan, background_tasks,
			reminded, blocked_this_turn)
			VALUES (1, 'claude', 's1', '/src/x', 'x', 'main', 'm1', 'working', 1, 1, 1, 1, 1, 1, 0, '[]', '[]', 0, 0,
			'[]', 3, 0, 0, 0, 0)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	got := load(t, s, 1, "s1")
	if got.State != domain.StateWorking || got.ToolCalls != 3 || !got.BeganClientAt.IsZero() {
		t.Errorf("after the upgrade: %+v", got)
	}
	var version int
	if err := s.read.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Errorf("schema version %d, %v", version, err)
	}
}

// A database of 0.1.x, with all that a session can own.
func TestUpgradeFromVersionTwo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	var queries []string
	for _, name := range []string{"0001_init.sql", "0002_began_client_at.sql"} {
		script, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		queries = append(queries, string(script))
	}
	queries = append(queries,
		"PRAGMA user_version = 2",
		"INSERT INTO machines (name, created_at) VALUES ('dev', 1)",
		`INSERT INTO sessions (machine_id, harness, harness_session_id, cwd, project, branch, model, state,
			state_since, started_at, last_client_at, main_client_at, last_event_at, last_change_at, ended_at, tools,
			finished_tools, turn_end_client_at, turn_ended, waits, tool_calls, calls_since_plan, background_tasks,
			reminded, blocked_this_turn, began_client_at)
			VALUES (1, 'claude', 's1', '/src/x', 'x', 'main', 'm1', 'quiet', 1, 1, 1, 1, 1, 1, 0, '[]', '[]', 0, 1,
			'[]', 3, 0, 0, 0, 0, 7)`,
		`INSERT INTO plans (session_id, number, goal, reason, revision, status, created_at, archived_at, last_item,
			worked_after, rearmed) VALUES (1, 1, 'g', '', 1, 'current', 1, 0, 1, 1, 1)`,
		`INSERT INTO items (session_id, plan_number, num, position, item_id, text, status, note, created_at, changed_at,
			status_at, started_at, finished_at) VALUES (1, 1, 1, 0, 'p1.1', 'a', 'done', '', 1, 1, 1, 0, 1)`,
		`INSERT INTO subagents (session_id, position, agent_id, type, started_at, last_event_at, ended_at,
			ended_client_at, last_client_at) VALUES (1, 0, 'a1', 'explore', 1, 1, 0, 0, 1)`,
	)
	for _, q := range queries {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	got := load(t, s, 1, "s1")
	if got.State != domain.StateQuiet || got.BeganClientAt.IsZero() || got.PromptID != "" || got.Command != "" ||
		got.PlanMode || got.TurnDone || got.LostWork || !got.Plan.Rearmed || got.Plan.Items[0].Kind != "" ||
		got.Plan.Items[0].Text != "a" || len(got.Subagents) != 1 || got.Subagents[0].Listed {
		t.Errorf("after the upgrade: %+v %+v", got, got.Plan)
	}
}

// An older server must not write to a database it does not know.
func TestNewerSchemaIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	s := openStore(t, path)
	if _, err := s.write.ExecContext(ctx, "PRAGMA user_version = 4"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, path); err == nil || !strings.Contains(err.Error(), "newer than this program") {
		t.Errorf("opened: %v", err)
	}
}

func TestConcurrentCallsLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f.db")
	stores := []*Store{openStore(t, path), openStore(t, path)}
	m := machine(t, stores[0], "dev")
	const each = 25
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				e := event(hookproto.EventPostToolUse, now)
				e.Tool, e.ToolUseID = "Bash", fmt.Sprintf("t%d-%d", w, i)
				_, err := stores[w%2].WithSession(ctx, m.ID, "claude", "s1", true, func(sess *domain.Session) ([]domain.Change, error) {
					_, changes := domain.ApplyEvent(sess, e, now)

					return changes, nil
				})
				if err != nil {
					t.Error(err)

					return
				}
			}
		}()
	}
	wg.Wait()
	if got := load(t, stores[0], m.ID, "s1"); got.ToolCalls != 4*each {
		t.Errorf("ToolCalls = %d, want %d", got.ToolCalls, 4*each)
	}
}

func TestUISessions(t *testing.T) {
	s := newStore(t)
	a, b := [32]byte{1}, [32]byte{2}
	if err := s.CreateUISession(ctx, a, "old", now); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateUISession(ctx, b, "new", now); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchUISession(ctx, b, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.UISession(ctx, b)
	if err != nil || got.Fingerprint != "new" || !got.CreatedAt.Equal(now) || !got.LastSeenAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("session: %+v %v", got, err)
	}
	if n, err := s.DeleteUISessionsExceptFingerprint(ctx, "new"); err != nil || n != 1 {
		t.Errorf("deleted %d, %v", n, err)
	}
	if _, err := s.UISession(ctx, a); !errors.Is(err, ErrNotFound) {
		t.Errorf("old fingerprint: %v", err)
	}
	if err := s.DeleteUISession(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UISession(ctx, b); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted: %v", err)
	}
}
