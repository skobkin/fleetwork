package fleet_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/fleet"
	"fleetwork/internal/hookproto"
	"fleetwork/internal/persistence/sqlite"
)

type clock struct {
	mu    sync.Mutex
	now   time.Time
	onNow func() // runs once, at the next reading
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	hook := c.onNow
	c.onNow = nil
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type recorder struct {
	mu        sync.Mutex
	calls     []string
	onCall    func()
	onSession func(id int64)
}

func (r *recorder) add(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fmt.Sprintf(format, args...))
	if r.onCall != nil {
		r.onCall()
	}
}

func (r *recorder) SessionChanged(id int64) {
	if r.onSession != nil {
		r.onSession(id)
	}
	r.add("changed %d", id)
}
func (r *recorder) SessionsRemoved(ids []int64) { r.add("removed %v", ids) }
func (r *recorder) MachinesChanged()            { r.add("machines") }

// take returns the calls since the last time, without machine notices.
func (r *recorder) take() []string {
	return slices.DeleteFunc(r.all(), func(c string) bool { return c == "machines" })
}

func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.calls
	r.calls = nil

	return out
}

type world struct {
	t     *testing.T
	path  string
	store *sqlite.Store
	clock *clock
	notes *recorder
	svc   *fleet.Service
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{
		t:     t,
		path:  filepath.Join(t.TempDir(), "db"),
		clock: &clock{now: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)},
		notes: &recorder{},
	}
	w.store = w.open()
	w.svc = fleet.New(w.store, fleet.Config{IdleEnd: 4 * time.Hour, Retention: 30 * 24 * time.Hour}, w.clock.Now, w.notes)

	return w
}

func (w *world) open() *sqlite.Store {
	w.t.Helper()
	store, err := sqlite.Open(context.Background(), w.path)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = store.Close() })

	return store
}

func (w *world) machine(name string) int64 {
	w.t.Helper()
	var hash [32]byte
	copy(hash[:], name)
	m, err := w.store.CreateMachine(context.Background(), name, name, hash, w.clock.Now())
	if err != nil {
		w.t.Fatal(err)
	}

	return m.ID
}

func (w *world) event(name string, mutate ...func(*hookproto.Event)) hookproto.Event {
	e := hookproto.Event{
		V: hookproto.Version, ClientVersion: "v1.0.0", Harness: hookproto.HarnessClaude, Event: name,
		At: w.clock.Now(), SessionID: "s1", CWD: "/src/app", Project: "app",
	}
	for _, m := range mutate {
		m(&e)
	}

	return e
}

func (w *world) send(machine int64, name string, mutate ...func(*hookproto.Event)) hookproto.Reply {
	w.t.Helper()
	reply, err := w.svc.HandleEvent(context.Background(), machine, w.event(name, mutate...))
	if err != nil {
		w.t.Fatal(err)
	}

	return reply
}

func (w *world) sessions() []sqlite.SessionRecord {
	w.t.Helper()
	records, err := w.store.ActiveSessions(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}

	return records
}

func (w *world) only() sqlite.SessionRecord {
	w.t.Helper()
	records := w.sessions()
	if len(records) != 1 {
		w.t.Fatalf("%d sessions", len(records))
	}

	return records[0]
}

func (w *world) sweep() {
	w.t.Helper()
	if err := w.svc.Sweep(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func tool(id string) func(*hookproto.Event) {
	return func(e *hookproto.Event) { e.Tool, e.ToolUseID = "Bash", id }
}

var me = fleet.Identity{Harness: hookproto.HarnessClaude, SessionID: "s1"}

func plan(items ...string) domain.SetPlanInput {
	in := domain.SetPlanInput{Goal: "ship it"}
	for _, text := range items {
		in.Items = append(in.Items, domain.SetItem{Text: text, Status: "in_progress"})
	}

	return in
}

func TestAnyEventRegisters(t *testing.T) {
	for _, name := range []string{
		hookproto.EventSessionStart, hookproto.EventUserPromptSubmit, hookproto.EventPreToolUse,
		hookproto.EventPostToolUse, hookproto.EventPermissionRequest, hookproto.EventStop, "SomethingNew",
	} {
		w := newWorld(t)
		m := w.machine("one")
		w.send(m, name, tool("t1"))
		r := w.only()
		if r.MachineID != m || r.HarnessSessionID != "s1" || r.CWD != "/src/app" {
			t.Errorf("%s: %+v", name, r.Session)
		}
	}
}

func TestEventReplyAndNotifications(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	reply := w.send(m, hookproto.EventSessionStart)
	if reply.Context != domain.StartText {
		t.Errorf("context %q", reply.Context)
	}
	id := w.only().ID
	want := []string{fmt.Sprintf("changed %d", id), "machines"}
	if got := w.notes.all(); !slices.Equal(got, want) {
		t.Errorf("first event: %v", got)
	}
	w.send(m, hookproto.EventUserPromptSubmit)
	if got := w.notes.all(); !slices.Equal(got, want[:1]) {
		t.Errorf("second event: %v", got)
	}
}

func TestInvalidEventChangesNothing(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	_, err := w.svc.HandleEvent(context.Background(), m,
		w.event(hookproto.EventStop, func(e *hookproto.Event) { e.CWD = "relative" }))
	if !errors.Is(err, fleet.ErrInvalidEvent) {
		t.Fatalf("error %v", err)
	}
	if len(w.sessions()) != 0 || len(w.notes.all()) != 0 {
		t.Error("something changed")
	}
}

func TestEventOfRevokedMachine(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	if _, err := w.store.RevokeKey(context.Background(), m, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := w.svc.HandleEvent(context.Background(), m, w.event(hookproto.EventStop))
	if !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Fatalf("error %v", err)
	}
	if _, err := w.svc.SetPlan(context.Background(), m, me, plan("a")); !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Fatalf("error %v", err)
	}
}

func TestTooManySessions(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	for i := range sqlite.MaxOpenSessions {
		w.send(m, hookproto.EventSessionStart, func(e *hookproto.Event) { e.SessionID = fmt.Sprint("x", i) })
	}
	_, err := w.svc.HandleEvent(context.Background(), m, w.event(hookproto.EventSessionStart))
	if !errors.Is(err, fleet.ErrTooManySessions) {
		t.Fatalf("error %v", err)
	}
}

func TestPlanCalls(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	w.notes.all()
	id := w.only().ID

	text, err := w.svc.SetPlan(context.Background(), m, me, plan("a", "b"))
	if err != nil || text != "0/2 done. New: p1.1, p1.2" {
		t.Fatalf("%q, %v", text, err)
	}
	if got := w.notes.take(); !slices.Equal(got, []string{fmt.Sprintf("changed %d", id)}) {
		t.Errorf("notified %v", got)
	}
	text, err = w.svc.UpdatePlan(context.Background(), m, me, domain.UpdatePlanInput{
		Updates: []domain.ItemUpdate{{ID: "p1.1", Status: "done"}},
	})
	if err != nil || text != "1/2 done" {
		t.Fatalf("%q, %v", text, err)
	}
	if got := w.notes.take(); !slices.Equal(got, []string{fmt.Sprintf("changed %d", id)}) {
		t.Errorf("notified %v", got)
	}

	_, err = w.svc.UpdatePlan(context.Background(), m, me, domain.UpdatePlanInput{
		Updates: []domain.ItemUpdate{{ID: "p1.2", Status: "done"}, {ID: "nope", Status: "done"}},
	})
	var input domain.InputError
	if !errors.As(err, &input) || !strings.Contains(input.Error(), "p1.1, p1.2") {
		t.Fatalf("error %v", err)
	}
	if got := w.notes.take(); len(got) != 0 {
		t.Errorf("notified %v", got)
	}
	if r := w.only(); r.Plan.Items[1].Status != domain.ItemInProgress {
		t.Error("a refused call changed the plan")
	}
}

func TestPlanCallsAreScopedToMachine(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("aaaa"), w.machine("bbbb")
	w.send(a, hookproto.EventUserPromptSubmit)
	if _, err := w.svc.SetPlan(context.Background(), a, me, plan("secret work")); err != nil {
		t.Fatal(err)
	}

	// Machine B knows nothing about A's session ID.
	_, err := w.svc.SetPlan(context.Background(), b, me, plan("hijack"))
	if !errors.Is(err, fleet.ErrUnknownSession) {
		t.Fatalf("set: %v", err)
	}
	_, err = w.svc.UpdatePlan(context.Background(), b, me,
		domain.UpdatePlanInput{Updates: []domain.ItemUpdate{{ID: "p1.1", Status: "done"}}})
	if !errors.Is(err, fleet.ErrUnknownSession) {
		t.Fatalf("update: %v", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "aaaa") {
		t.Errorf("leak: %v", err)
	}

	// With its own session of the same ID, B changes only that one.
	w.send(b, hookproto.EventSessionEnd)
	w.send(b, hookproto.EventUserPromptSubmit)
	if _, err := w.svc.SetPlan(context.Background(), b, me, plan("own")); err != nil {
		t.Fatal(err)
	}
	for _, r := range w.sessions() {
		want := "secret work"
		if r.MachineID == b {
			want = "own"
		}
		if len(r.Plan.Items) != 1 || r.Plan.Items[0].Text != want {
			t.Errorf("machine %d: %+v", r.MachineID, r.Plan.Items)
		}
	}
}

func TestPlanCallsRefused(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	w.notes.all()

	for name, tc := range map[string]struct {
		id   fleet.Identity
		want error
	}{
		"sub-agent": {fleet.Identity{Harness: "claude", SessionID: "s1", AgentID: "a1"}, fleet.ErrSubagent},
		"unknown":   {fleet.Identity{Harness: "claude", SessionID: "s2"}, fleet.ErrUnknownSession},
		"harness":   {fleet.Identity{Harness: "codex", SessionID: "s1"}, fleet.ErrUnknownSession},
	} {
		_, err := w.svc.SetPlan(context.Background(), m, tc.id, plan("a"))
		var input domain.InputError
		if !errors.Is(err, tc.want) || !errors.As(err, &input) {
			t.Errorf("%s set: %v", name, err)
		}
		_, err = w.svc.UpdatePlan(context.Background(), m, tc.id, domain.UpdatePlanInput{})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s update: %v", name, err)
		}
	}
	if w.only().Plan != nil || len(w.notes.all()) != 0 {
		t.Error("something changed")
	}
}

// Review Focus 1: hook processes of parallel tool calls arrive in any order.
func TestParallelToolCalls(t *testing.T) {
	for round := range 10 {
		w := newWorld(t)
		m := w.machine("one")
		w.send(m, hookproto.EventUserPromptSubmit)
		events := []hookproto.Event{
			w.event(hookproto.EventPreToolUse, tool("t1")),
			w.event(hookproto.EventPreToolUse, tool("t2")),
			w.event(hookproto.EventPostToolUse, tool("t1")),
			w.event(hookproto.EventPostToolUse, tool("t2")),
		}
		if round%2 == 1 {
			slices.Reverse(events)
		}
		var wg sync.WaitGroup
		for _, e := range events {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := w.svc.HandleEvent(context.Background(), m, e); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		r := w.only()
		if r.ToolCalls != 2 || len(r.Tools) != 0 {
			t.Fatalf("round %d: %d calls, %d in flight", round, r.ToolCalls, len(r.Tools))
		}
	}
}

func TestMachineUseIsRecordedOncePerMinute(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	get := func() sqlite.Machine {
		machines, err := w.store.Machines(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		return machines[0]
	}
	start := w.clock.Now()
	w.send(m, hookproto.EventSessionStart)
	if got := get(); got.LastUsedAt == nil || !got.LastUsedAt.Equal(start) || got.ClientVersion != "v1.0.0" {
		t.Fatalf("first use: %+v", got)
	}
	w.clock.Advance(30 * time.Second)
	w.send(m, hookproto.EventUserPromptSubmit)
	if got := get(); !got.LastUsedAt.Equal(start) {
		t.Errorf("written again after 30 s")
	}
	w.send(m, hookproto.EventUserPromptSubmit, func(e *hookproto.Event) { e.ClientVersion = "v1.1.0" })
	if got := get(); got.ClientVersion != "v1.1.0" {
		t.Errorf("version %q", got.ClientVersion)
	}
	w.clock.Advance(time.Minute)
	if _, err := w.svc.SetPlan(context.Background(), m, me, plan("a")); err != nil {
		t.Fatal(err)
	}
	if got := get(); !got.LastUsedAt.Equal(w.clock.Now()) || got.ClientVersion != "v1.1.0" {
		t.Errorf("plan call: %+v", got)
	}
	// A leading "v" is not another version.
	before := get()
	w.clock.Advance(time.Second)
	w.send(m, hookproto.EventStop, func(e *hookproto.Event) { e.ClientVersion = "1.1.0" })
	if got := get(); !got.LastUsedAt.Equal(*before.LastUsedAt) {
		t.Error("written again for the same version")
	}
}

func TestUpdatesAreBounded(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	w.send(m, hookproto.EventUserPromptSubmit)
	if _, err := w.svc.SetPlan(context.Background(), m, me, plan("a")); err != nil {
		t.Fatal(err)
	}
	var in domain.UpdatePlanInput
	for i := range domain.MaxItems + 1 {
		status := "done"
		if i%2 == 0 {
			status = "pending"
		}
		in.Updates = append(in.Updates, domain.ItemUpdate{ID: "p1.1", Status: status})
	}
	_, err := w.svc.UpdatePlan(context.Background(), m, me, in)
	var input domain.InputError
	if !errors.As(err, &input) {
		t.Fatalf("error %v", err)
	}
	in.Updates = in.Updates[:domain.MaxItems]
	if _, err := w.svc.UpdatePlan(context.Background(), m, me, in); err != nil {
		t.Fatal(err)
	}
}

// The key is checked before the body is read, so writing checks it again.
func TestReplacedKeyCannotWrite(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	var old [32]byte
	copy(old[:], "one")
	ctx := sqlite.WithKey(context.Background(), old)
	if _, err := w.svc.HandleEvent(ctx, m, w.event(hookproto.EventUserPromptSubmit)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.ReplaceKey(context.Background(), m, "newprefix", [32]byte{9}, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	w.notes.all()
	if _, err := w.svc.HandleEvent(ctx, m, w.event(hookproto.EventStop)); !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Errorf("event: %v", err)
	}
	if _, err := w.svc.SetPlan(ctx, m, me, plan("a")); !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Errorf("plan: %v", err)
	}
	if r := w.only(); r.Plan != nil || r.State != domain.StateWorking || len(w.notes.all()) != 0 {
		t.Error("something changed")
	}
}

// What a notification announces must already be readable.
func TestNotifiesAfterCommit(t *testing.T) {
	w := newWorld(t)
	m := w.machine("one")
	var read []string
	w.notes.onSession = func(id int64) {
		d, err := w.store.Session(context.Background(), id)
		if err != nil {
			read = append(read, err.Error())

			return
		}
		goal := ""
		if d.Plan != nil {
			goal = d.Plan.Goal
		}
		read = append(read, string(d.State)+" "+goal)
	}
	w.send(m, hookproto.EventUserPromptSubmit)
	if _, err := w.svc.SetPlan(context.Background(), m, me, plan("a")); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(domain.UnconfirmedAfter)
	w.sweep()
	want := []string{"working ", "working ship it", "quiet ship it"}
	if !slices.Equal(read, want) {
		t.Errorf("read %q, want %q", read, want)
	}
}

func TestDeleteMachine(t *testing.T) {
	w := newWorld(t)
	gone, kept := w.machine("gone"), w.machine("kept")
	event := func(machine int64, name, session string) error {
		_, err := w.svc.HandleEvent(context.Background(), machine, hookproto.Event{
			V: 1, ClientVersion: "1.0.0", Harness: "claude", Event: name, At: w.clock.Now(),
			SessionID: session, CWD: "/src",
		})

		return err
	}
	for _, c := range []struct {
		machine       int64
		name, session string
	}{{gone, "UserPromptSubmit", "one"}, {gone, "SessionEnd", "one"}, {gone, "UserPromptSubmit", "two"},
		{kept, "UserPromptSubmit", "three"}} {
		if err := event(c.machine, c.name, c.session); err != nil {
			t.Fatal(err)
		}
	}
	w.notes.all()

	if err := w.svc.DeleteMachine(context.Background(), gone); err != nil {
		t.Fatal(err)
	}
	if calls := w.notes.all(); !slices.Equal(calls, []string{"removed [1 2]", "machines"}) {
		t.Errorf("%q", calls)
	}
	if err := w.svc.DeleteMachine(context.Background(), gone); !errors.Is(err, sqlite.ErrNotFound) {
		t.Errorf("again: %v", err)
	}
	if calls := w.notes.all(); len(calls) != 0 {
		t.Errorf("told of nothing: %q", calls)
	}

	// What was under way counts as revoked, and brings nothing back.
	if err := event(gone, "UserPromptSubmit", "two"); !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Errorf("event: %v", err)
	}
	_, err := w.svc.SetPlan(context.Background(), gone, fleet.Identity{Harness: "claude", SessionID: "two"},
		domain.SetPlanInput{Goal: "g", Items: []domain.SetItem{{Text: "t"}}})
	if !errors.Is(err, fleet.ErrMachineRevoked) {
		t.Errorf("plan: %v", err)
	}
	// Nothing is left to report about the deleted sessions.
	if err := w.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls := w.notes.take(); len(calls) != 0 {
		t.Errorf("sweep: %q", calls)
	}
}

// The sweeper has listed a session when its machine is deleted.
func TestDeleteMachineDuringSweep(t *testing.T) {
	w := newWorld(t)
	m := w.machine("gone")
	if _, err := w.svc.HandleEvent(context.Background(), m, hookproto.Event{
		V: 1, Harness: "claude", Event: "UserPromptSubmit", At: w.clock.Now(), SessionID: "one", CWD: "/src",
	}); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(24 * time.Hour)
	// The sweeper reads the clock once it has the list.
	w.clock.onNow = func() {
		if err := w.svc.DeleteMachine(context.Background(), m); err != nil {
			t.Error(err)
		}
	}
	if err := w.svc.Sweep(context.Background()); err != nil {
		t.Errorf("sweep: %v", err)
	}
}
