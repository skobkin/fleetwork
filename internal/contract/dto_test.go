package contract

import (
	"bytes"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/domain"
	"fleetwork/internal/hookproto"
)

var update = flag.Bool("update", false, "rewrite the fixtures in testdata")

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

func ptr(t time.Time) *time.Time { return &t }

func record(state domain.State) domain.SessionRecord {
	r := domain.SessionRecord{
		MachineName: "dev-vm",
		Session: domain.Session{
			ID: 7, MachineID: 2, Harness: "claude", HarnessSessionID: "270ef77e-4bec-4472-b01a-6d1e0cc02fa9",
			CWD: "/home/dev/src/example", Project: "example", Branch: "main", Model: "claude-sonnet-5-6",
			State: state, StateSince: ago(time.Minute), StartedAt: ago(time.Hour),
			LastEventAt: ago(time.Minute), LastChangeAt: ago(time.Minute), ToolCalls: 23,
		},
	}
	item := func(n, status string, started, finished *time.Time) domain.Item {
		return domain.Item{
			ID: "p1." + n, Text: "Step " + n, Status: domain.ItemStatus(status),
			CreatedAt: ago(50 * time.Minute), ChangedAt: ago(time.Minute), StatusAt: ago(time.Minute),
			StartedAt: started, FinishedAt: finished, Kind: map[string]domain.ItemKind{"1": "research", "2": "code"}[n],
		}
	}
	plan := &domain.Plan{
		ID: 1, Goal: "Add login", Revision: 1, Status: domain.PlanCurrent, CreatedAt: ago(50 * time.Minute),
		Items: []domain.Item{
			item("1", "done", ptr(ago(40*time.Minute)), ptr(ago(30*time.Minute))),
			item("2", "in_progress", ptr(ago(30*time.Minute)), nil),
			item("3", "pending", nil, nil),
		},
	}
	// Blocked and taken up again since it was first started.
	plan.Items[1].StatusAt = ago(5 * time.Minute)
	switch state {
	case domain.StateWorking:
		r.Plan = plan
		r.Tools = []domain.ToolInFlight{{ID: "toolu_01", Name: "Bash", StartedAt: ago(2 * time.Minute)}}
		r.Subagents = []domain.Subagent{
			{ID: "a1", Type: "general-purpose", StartedAt: ago(5 * time.Minute)},
			{ID: "a0", Type: "Explore", StartedAt: ago(20 * time.Minute), EndedAt: ptr(ago(10 * time.Minute))},
		}
	case domain.StateWaiting:
		// Longer than the last activity: a sub-agent is still busy.
		r.StateSince = ago(5 * time.Minute)
		r.Plan = plan
		r.Plan.Items[1].Status = domain.ItemBlocked
		r.Plan.Items[1].Note = "Which provider?"
	case domain.StateIdle:
		r.Harness, r.Model, r.Branch = "codex", "gpt-6.3-astra", ""
	case domain.StateQuiet:
		r.Plan = plan
		r.LastEventAt, r.LastChangeAt = ago(150*time.Minute), ago(5*time.Minute)
		r.LostWork = true
	case domain.StateEnded:
		r.Plan = plan
		for i := range r.Plan.Items {
			r.Plan.Items[i].Status, r.Plan.Items[i].FinishedAt = domain.ItemDone, ptr(ago(10*time.Minute))
		}
		r.EndedAt = ptr(ago(time.Minute))
	}

	return r
}

// allDone finishes every item of the record's plan.
func allDone(r *domain.SessionRecord) {
	for i := range r.Plan.Items {
		r.Plan.Items[i].Status, r.Plan.Items[i].FinishedAt = domain.ItemDone, ptr(ago(10*time.Minute))
	}
}

// planOver is a later command at work after the plan was finished.
func planOver() domain.SessionRecord {
	r := record(domain.StateWorking)
	allDone(&r)
	r.Plan.Rearmed, r.Command = true, "code-review"

	return r
}

// planning has no plan yet and is in plan mode.
func planning() domain.SessionRecord {
	r := record(domain.StateWorking)
	r.Plan, r.PlanMode, r.Subagents = nil, true, nil

	return r
}

func finished() domain.SessionRecord {
	r := record(domain.StateQuiet)
	r.State, r.LostWork, r.TurnDone = domain.StateIdle, false, true
	allDone(&r)

	return r
}

// silent has a long tool running and was last heard from long ago.
func silent() domain.SessionRecord {
	r := record(domain.StateWorking)
	r.LastEventAt, r.LastChangeAt = ago(40*time.Minute), ago(40*time.Minute)
	r.Tools[0].StartedAt, r.Subagents = ago(40*time.Minute), nil

	return r
}

func detail() domain.SessionDetail {
	r := record(domain.StateWorking)
	old := domain.Plan{
		ID: 1, Goal: "Look around", Reason: "scope grew", Revision: 2, Status: domain.PlanArchived,
		CreatedAt: ago(time.Hour), ArchivedAt: ptr(ago(50 * time.Minute)),
		Items: []domain.Item{{
			ID: "p1.1", Text: "Read the code", Status: domain.ItemCancelled, Note: "not needed",
			CreatedAt: ago(time.Hour), ChangedAt: ago(50 * time.Minute), FinishedAt: ptr(ago(50 * time.Minute)),
		}},
	}
	r.Plan.ID = 2
	for i := range r.Plan.Items {
		r.Plan.Items[i].ID = strings.Replace(r.Plan.Items[i].ID, "p1.", "p2.", 1)
	}

	return domain.SessionDetail{
		SessionRecord: r,
		Plans:         []domain.Plan{*r.Plan, old},
		Events: []domain.Event{
			{ID: 12, At: ago(time.Minute), Kind: domain.ChangeItem, Data: map[string]string{"id": "p2.1", "status": "done"}},
			{ID: 3, At: ago(time.Hour), Kind: domain.ChangeSessionStarted, Data: nil},
		},
	}
}

func machines() []domain.Machine {
	return []domain.Machine{
		{
			ID: 2, Name: "dev-vm", KeyPrefix: "abcd2345", CreatedAt: ago(48 * time.Hour),
			LastUsedAt: ptr(ago(time.Minute)), ClientVersion: "v0.9.0", OpenSessions: 4,
		},
		{ID: 3, Name: "old laptop", CreatedAt: ago(72 * time.Hour), RevokedAt: ptr(ago(24 * time.Hour))},
	}
}

func tokens() []domain.APIToken {
	return []domain.APIToken{
		{ID: 1, Name: "phone", Prefix: "abcd2345", CreatedAt: ago(48 * time.Hour), LastUsedAt: ptr(ago(time.Minute))},
		{ID: 3, Name: "tablet", Prefix: "wxyz6789", CreatedAt: ago(time.Hour)},
	}
}

// fixtures are the shared examples; the schema is the OpenAPI component.
func fixtures() map[string]struct {
	schema string
	value  any
} {
	type f = struct {
		schema string
		value  any
	}
	summary := func(s domain.State) Summary { return FromSession(record(s), now) }
	vm := FromMachine(machines()[0], "v1.0.0")
	next := int64(5)
	out := map[string]f{
		"detail": {"Detail", FromDetail(detail(), now)},
		"event": {"Event", hookproto.Event{
			V: 1, ClientVersion: "v1.0.0", Harness: "claude", Event: hookproto.EventPreToolUse, At: now,
			SessionID: "270ef77e-4bec-4472-b01a-6d1e0cc02fa9", AgentID: "a77a1e47a52455ce5", AgentType: "general-purpose",
			CWD: "/home/dev/src/example", Project: "example", Branch: "main", Model: "claude-sonnet-5-6",
			PermissionMode: "default", Source: "startup", Tool: "Bash", ToolUseID: "toolu_01S1FwuXzQNpRdv6NVoqoer2",
			Notification: "permission_prompt", StopHookActive: true, BackgroundTasks: 1,
			PromptID: "c130e249-1857-4018-8414-3b86dd287e63", Command: "code-review", Report: true,
			BackgroundAgents: []string{"a11a62e61e5ba7b42"}, AgentsListed: true,
			SpawnedAgent: "a77a1e47a52455ce5", SpawnedBackground: true,
		}},
		"reply_context": {"Reply", hookproto.Reply{Context: domain.SubagentText, ServerVersion: "v1.0.0"}},
		"reply_block": {"Reply", hookproto.Reply{
			Block: "Fleetwork items still in progress: p1.2.", ServerVersion: "v1.0.0",
		}},
		"ws_snapshot": {"WSMessage", Snapshot(now, []Summary{
			summary(domain.StateWorking), summary(domain.StateWaiting), summary(domain.StateIdle),
		})},
		"ws_snapshot_empty":  {"WSMessage", Snapshot(now, nil)},
		"ws_session":         {"WSMessage", SessionMessage(now, summary(domain.StateEnded))},
		"ws_session_removed": {"WSMessage", SessionRemoved(7)},
		"ws_machines":        {"WSMessage", MachinesChanged()},
		"ws_ping":            {"WSMessage", Ping(now)},
		"me":                 {"Me", Me{Version: "v1.0.0", PublicURL: "https://fw.example.com", RetentionDays: 30}},
		"sessions":           {"SessionList", SessionList{Sessions: []Summary{summary(domain.StateEnded)}, NextBefore: &next}},
		"machines":           {"MachineList", MachineList{Machines: []Machine{vm, FromMachine(machines()[1], "v1.0.0")}}},
		"machine_key":        {"MachineKey", MachineKey{Machine: vm, Key: "fw_abcd2345_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}},
		"api_tokens":         {"APITokenList", APITokenList{Tokens: []APIToken{FromAPIToken(tokens()[0]), FromAPIToken(tokens()[1])}}},
		"api_token_secret": {"APITokenSecret", APITokenSecret{
			Token: FromAPIToken(tokens()[1]), Secret: "fwa_wxyz6789_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		}},
		"problem": {"Problem", Problem{Type: "about:blank", Title: "Unauthorized", Status: 401, Detail: "sign in first"}},
	}
	for name, rec := range map[string]domain.SessionRecord{
		"plan_over": planOver(), "planning": planning(), "finished": finished(), "silent": silent(),
	} {
		out["summary_"+name] = f{"Summary", FromSession(rec, now)}
	}
	for _, s := range []domain.State{
		domain.StateWorking, domain.StateWaiting, domain.StateIdle, domain.StateQuiet, domain.StateEnded,
	} {
		out["summary_"+string(s)] = f{"Summary", summary(s)}
	}

	return out
}

func TestFixtures(t *testing.T) {
	all := fixtures()
	for name, fixture := range all {
		got, err := json.MarshalIndent(fixture.value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, '\n')
		file := filepath.Join("testdata", name+".json")
		if *update {
			if err := os.WriteFile(file, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from its fixture (go test ./internal/contract -update):\n%s", name, got)
		}
	}
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) != len(all) {
		t.Errorf("%d fixture files for %d fixtures, %v", len(files), len(all), err)
	}
}

func keys(t *testing.T, v any) []string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}

	return slices.Sorted(maps.Keys(m))
}

// The names are a contract with the frontend and the client.
func TestJSONNames(t *testing.T) {
	d := FromDetail(detail(), now)
	summary := "id machine harness harness_session_id project cwd branch model state unconfirmed pinned goal counts " +
		"items plan_over finished planning command badges tool background_tasks subagents subagent_count tool_calls " +
		"started_at state_since last_change_at last_activity_at ended_at"
	for name, c := range map[string]struct {
		value any
		want  string
	}{
		"summary":      {FromSession(record(domain.StateIdle), now), summary},
		"detail":       {d, summary + " plans events"},
		"counts":       {d.Counts, "total done in_progress blocked pending cancelled"},
		"machine":      {d.Machine, "id name"},
		"tool":         {d.Tool, "name started_at"},
		"subagent":     {d.Subagents[0], "id type started_at ended_at"},
		"plan":         {d.Plans[0], "id goal reason revision status created_at archived_at items"},
		"item":         {d.Plans[0].Items[0], "id text status kind note created_at changed_at status_at started_at finished_at"},
		"summary item": {d.Items[0], "id text status kind status_at started_at"},
		"event":        {d.Events[0], "id at kind data"},
		"Machine": {
			FromMachine(domain.Machine{}, "dev"),
			"id name key_prefix created_at last_used_at revoked_at client_version client_outdated open_sessions",
		},
		"APIToken": {FromAPIToken(domain.APIToken{}), "id name prefix created_at last_used_at"},
	} {
		want := strings.Fields(c.want)
		slices.Sort(want)
		if got := keys(t, c.value); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

func TestSummaryRules(t *testing.T) {
	working := FromSession(record(domain.StateWorking), now)
	if *working.Goal != "Add login" || working.Items[1].Text != "Step 2" || working.Items[1].Kind != "code" ||
		working.Items[2].Kind != "" || working.Counts.Total != 3 || working.Counts.Done != 1 || working.SubagentCount != 2 {
		t.Errorf("plan fields: %+v", working)
	}
	if len(working.Subagents) != 1 || len(FromDetail(detail(), now).Subagents) != 2 {
		t.Error("a summary lists only running sub-agents, a detail all of them")
	}
	if working.Tool == nil || working.Tool.Name != "Bash" || working.Unconfirmed || working.Pinned {
		t.Errorf("working: %+v", working)
	}
	if !FromSession(record(domain.StateWaiting), now).Pinned {
		t.Error("waiting is pinned")
	}
	idle := record(domain.StateIdle)
	idle.Tools = []domain.ToolInFlight{{ID: "t", Name: "Bash"}}
	s := FromSession(idle, now)
	if s.Tool != nil || s.Goal != nil || s.Items == nil || len(s.Items) != 0 ||
		!slices.Equal(s.Badges, []domain.Badge{domain.BadgeNoPlan}) {
		t.Errorf("idle: %+v", s)
	}
	if o := FromSession(planOver(), now); !o.PlanOver || o.Command != "code-review" || o.Goal == nil || len(o.Items) != 3 {
		t.Errorf("plan over: %+v", o)
	}
	if p := FromSession(planning(), now); !p.Planning || p.Finished || len(p.Badges) != 0 {
		t.Errorf("planning: %+v", p)
	}
	if !FromSession(finished(), now).Finished || working.Finished {
		t.Error("finished is wrong")
	}
	if q := FromSession(record(domain.StateQuiet), now); !q.Unconfirmed || q.State != domain.StateQuiet {
		t.Errorf("lost work: %+v", q)
	}
	if FromSession(silent(), now).Unconfirmed {
		t.Error("working is never unconfirmed")
	}
}

func TestClientOutdated(t *testing.T) {
	for _, c := range []struct {
		client, server string
		want           bool
	}{
		{"v0.9.0", "v1.0.0", true}, {"v1.0.0", "v1.0.0", false}, {"1.2.0", "v1.10.0", true},
		{"v1.10.0", "v1.9.9", false}, {"v1.0.0-2-gabc123", "v1.0.1", true}, {"", "v1.0.0", false},
		{"dev", "v1.0.0", false}, {"v1.0.0", "dev", false},
	} {
		if got := FromMachine(domain.Machine{ClientVersion: c.client}, c.server).ClientOutdated; got != c.want {
			t.Errorf("client %q, server %q: %v", c.client, c.server, got)
		}
	}
}
