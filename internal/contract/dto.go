// Package contract defines the JSON the server and the web interface exchange.
// The fixtures in testdata are the shared examples of it, and
// internal/apidocs/openapi.yaml describes the same types.
//
// Lists are never null.
package contract

import (
	"strconv"
	"strings"
	"time"

	"fleetwork/internal/domain"
)

// WebSocket message types.
const (
	TypeSnapshot        = "snapshot"
	TypeSession         = "session"
	TypeSessionRemoved  = "session_removed"
	TypeMachinesChanged = "machines_changed"
	TypePing            = "ping"
)

// MachineRef names the machine of a session.
type MachineRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Counts are a plan's items by status; Total leaves out cancelled ones.
type Counts struct {
	Total      int `json:"total"`
	Done       int `json:"done"`
	InProgress int `json:"in_progress"`
	Blocked    int `json:"blocked"`
	Pending    int `json:"pending"`
	Cancelled  int `json:"cancelled"`
}

// Tool is a running tool.
type Tool struct {
	Name      string    `json:"name"`
	StartedAt time.Time `json:"started_at"`
}

// Subagent is a sub-agent of a session.
type Subagent struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
}

// Summary is a session as the overview shows it.
type Summary struct {
	ID               int64          `json:"id"`
	Machine          MachineRef     `json:"machine"`
	Harness          string         `json:"harness"`
	HarnessSessionID string         `json:"harness_session_id"`
	Project          string         `json:"project"`
	CWD              string         `json:"cwd"`
	Branch           string         `json:"branch"`
	Model            string         `json:"model"`
	State            domain.State   `json:"state"`
	Unconfirmed      bool           `json:"unconfirmed"`
	Pinned           bool           `json:"pinned"`
	Goal             *string        `json:"goal"`
	Counts           Counts         `json:"counts"`
	Items            []ItemSummary  `json:"items"`
	PlanOver         bool           `json:"plan_over"` // goal, counts and items describe an earlier task
	Finished         bool           `json:"finished"`
	Planning         bool           `json:"planning"` // in plan mode
	Command          string         `json:"command"`
	Badges           []domain.Badge `json:"badges"`
	Tool             *Tool          `json:"tool"`
	BackgroundTasks  int            `json:"background_tasks"`
	Subagents        []Subagent     `json:"subagents"` // running ones; all in a Detail
	SubagentCount    int            `json:"subagent_count"`
	ToolCalls        int            `json:"tool_calls"`
	StartedAt        time.Time      `json:"started_at"`
	StateSince       time.Time      `json:"state_since"`
	LastChangeAt     time.Time      `json:"last_change_at"`
	LastActivityAt   time.Time      `json:"last_activity_at"`
	EndedAt          *time.Time     `json:"ended_at"`
}

// ItemSummary is one item of the current plan as the overview shows it.
type ItemSummary struct {
	ID        string            `json:"id"`
	Text      string            `json:"text"`
	Status    domain.ItemStatus `json:"status"`
	Kind      domain.ItemKind   `json:"kind"`
	StatusAt  time.Time         `json:"status_at"` // when the status last changed
	StartedAt *time.Time        `json:"started_at"`
}

// Item is one plan item.
type Item struct {
	ID         string            `json:"id"`
	Text       string            `json:"text"`
	Status     domain.ItemStatus `json:"status"`
	Kind       domain.ItemKind   `json:"kind"`
	Note       string            `json:"note"`
	CreatedAt  time.Time         `json:"created_at"`
	ChangedAt  time.Time         `json:"changed_at"`
	StatusAt   time.Time         `json:"status_at"` // when the status last changed
	StartedAt  *time.Time        `json:"started_at"`
	FinishedAt *time.Time        `json:"finished_at"`
}

// Plan is one plan of a session.
type Plan struct {
	ID         int               `json:"id"`
	Goal       string            `json:"goal"`
	Reason     string            `json:"reason"`
	Revision   int               `json:"revision"`
	Status     domain.PlanStatus `json:"status"`
	CreatedAt  time.Time         `json:"created_at"`
	ArchivedAt *time.Time        `json:"archived_at"`
	Items      []Item            `json:"items"`
}

// Event is one timeline entry.
type Event struct {
	ID   int64             `json:"id"`
	At   time.Time         `json:"at"`
	Kind string            `json:"kind"`
	Data map[string]string `json:"data"`
}

// Detail is a session with its plans and timeline, newest first.
type Detail struct {
	Summary
	Plans  []Plan  `json:"plans"`
	Events []Event `json:"events"`
}

// Machine is a machine as the machines page shows it.
type Machine struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	KeyPrefix      *string    `json:"key_prefix"` // null while revoked
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	RevokedAt      *time.Time `json:"revoked_at"`
	ClientVersion  *string    `json:"client_version"`
	ClientOutdated bool       `json:"client_outdated"`
	OpenSessions   int        `json:"open_sessions"`
}

// APIToken is the token of an app as the interface lists it.
type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// APITokenList answers GET /api/v1/tokens.
type APITokenList struct {
	Tokens []APIToken `json:"tokens"`
}

// APITokenSecret answers the call that creates a token. It is the only time the
// secret is shown.
type APITokenSecret struct {
	Token  APIToken `json:"token"`
	Secret string   `json:"secret"`
}

// APITokenRequest is the body of POST /api/v1/tokens.
type APITokenRequest struct {
	Name string `json:"name"`
}

// Me answers GET /api/v1/me.
type Me struct {
	Version       string `json:"version"`
	PublicURL     string `json:"public_url"`
	RetentionDays int    `json:"retention_days"`
}

// SessionList answers GET /api/v1/sessions. NextBefore is the value of the
// before parameter for the next page, null when there is none.
type SessionList struct {
	Sessions   []Summary `json:"sessions"`
	NextBefore *int64    `json:"next_before"`
}

// MachineList answers GET /api/v1/machines.
type MachineList struct {
	Machines []Machine `json:"machines"`
}

// MachineKey answers the calls that create a key. It is the only time the key
// is shown.
type MachineKey struct {
	Machine Machine `json:"machine"`
	Key     string  `json:"key"`
}

// LoginRequest is the body of POST /api/v1/login.
type LoginRequest struct {
	Password string `json:"password"`
}

// MachineRequest is the body of POST /api/v1/machines.
type MachineRequest struct {
	Name string `json:"name"`
}

// Problem is an application/problem+json error.
type Problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

// WSMessage is what the server sends on the WebSocket. Use the constructors.
type WSMessage struct {
	Type       string    `json:"type"`
	ServerTime time.Time `json:"server_time,omitzero"`
	Sessions   []Summary `json:"sessions,omitzero"` // kept when empty
	Session    *Summary  `json:"session,omitempty"`
	ID         int64     `json:"id,omitempty"`
}

// Snapshot replaces everything the browser knows.
func Snapshot(now time.Time, sessions []Summary) WSMessage {
	if sessions == nil {
		sessions = []Summary{}
	}

	return WSMessage{Type: TypeSnapshot, ServerTime: now.UTC(), Sessions: sessions}
}

// SessionMessage adds or updates one session.
func SessionMessage(now time.Time, session Summary) WSMessage {
	return WSMessage{Type: TypeSession, ServerTime: now.UTC(), Session: &session}
}

// SessionRemoved drops one session.
func SessionRemoved(id int64) WSMessage { return WSMessage{Type: TypeSessionRemoved, ID: id} }

// MachinesChanged tells the browser to fetch the machines again.
func MachinesChanged() WSMessage { return WSMessage{Type: TypeMachinesChanged} }

// Ping shows a quiet connection to be alive; browsers can't see protocol pings.
func Ping(now time.Time) WSMessage { return WSMessage{Type: TypePing, ServerTime: now.UTC()} }

// FromSession summarises a session as of now.
func FromSession(rec domain.SessionRecord, now time.Time) Summary {
	s := &rec.Session
	out := Summary{
		ID:      s.ID,
		Machine: MachineRef{ID: s.MachineID, Name: rec.MachineName},
		Harness: s.Harness, HarnessSessionID: s.HarnessSessionID,
		Project: s.Project, CWD: s.CWD, Branch: s.Branch, Model: s.Model,
		State: s.State, Unconfirmed: domain.Unconfirmed(s), Pinned: domain.Pinned(s, now),
		Items: []ItemSummary{}, Badges: append([]domain.Badge{}, domain.Badges(s)...),
		Finished: domain.Finished(s), Planning: s.PlanMode, Command: s.Command,
		BackgroundTasks: s.BackgroundTasks,
		Subagents:       subagents(s.Subagents, true),
		SubagentCount:   len(s.Subagents),
		ToolCalls:       s.ToolCalls,
		StartedAt:       s.StartedAt, LastChangeAt: s.LastChangeAt, StateSince: s.StateSince, LastActivityAt: s.LastEventAt, EndedAt: s.EndedAt,
	}
	if tool, ok := domain.CurrentTool(s); ok && (s.State == domain.StateWorking || s.State == domain.StateWaiting) {
		out.Tool = &Tool{Name: tool.Name, StartedAt: tool.StartedAt}
	}
	if p := s.Plan; p != nil {
		out.Goal = &p.Goal
		out.Counts = Counts(p.Counts())
		out.PlanOver = p.Rearmed
		for _, it := range p.Items {
			out.Items = append(out.Items, ItemSummary{
				ID: it.ID, Text: it.Text, Status: it.Status, Kind: it.Kind, StatusAt: it.StatusAt, StartedAt: it.StartedAt,
			})
		}
	}

	return out
}

// FromDetail describes a session with all it has.
func FromDetail(d domain.SessionDetail, now time.Time) Detail {
	out := Detail{Summary: FromSession(d.SessionRecord, now), Plans: []Plan{}, Events: []Event{}}
	out.Subagents = subagents(d.Subagents, false)
	for _, p := range d.Plans {
		plan := Plan{
			ID: p.ID, Goal: p.Goal, Reason: p.Reason, Revision: p.Revision, Status: p.Status,
			CreatedAt: p.CreatedAt, ArchivedAt: p.ArchivedAt, Items: []Item{},
		}
		for _, it := range p.Items {
			plan.Items = append(plan.Items, Item{
				ID: it.ID, Text: it.Text, Status: it.Status, Kind: it.Kind, Note: it.Note,
				CreatedAt: it.CreatedAt, ChangedAt: it.ChangedAt, StatusAt: it.StatusAt, StartedAt: it.StartedAt,
				FinishedAt: it.FinishedAt,
			})
		}
		out.Plans = append(out.Plans, plan)
	}
	for _, e := range d.Events {
		data := e.Data
		if data == nil {
			data = map[string]string{}
		}
		out.Events = append(out.Events, Event{ID: e.ID, At: e.At, Kind: e.Kind, Data: data})
	}

	return out
}

func subagents(all []domain.Subagent, runningOnly bool) []Subagent {
	out := []Subagent{}
	for _, a := range all {
		if !runningOnly || a.EndedAt == nil {
			out = append(out, Subagent{ID: a.ID, Type: a.Type, StartedAt: a.StartedAt, EndedAt: a.EndedAt})
		}
	}

	return out
}

// FromMachine describes a machine; its client is outdated if it is older than
// serverVersion.
func FromMachine(m domain.Machine, serverVersion string) Machine {
	optional := func(v string) *string {
		if v == "" {
			return nil
		}

		return &v
	}

	return Machine{
		ID: m.ID, Name: m.Name, KeyPrefix: optional(m.KeyPrefix), CreatedAt: m.CreatedAt,
		LastUsedAt: m.LastUsedAt, RevokedAt: m.RevokedAt, ClientVersion: optional(m.ClientVersion),
		ClientOutdated: older(m.ClientVersion, serverVersion), OpenSessions: m.OpenSessions,
	}
}

// FromAPIToken describes an app's token.
func FromAPIToken(t domain.APIToken) APIToken {
	return APIToken{ID: t.ID, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt}
}

// older compares the release numbers of two versions such as v1.2.3. Anything
// else, such as a development build, is never older.
func older(a, b string) bool {
	x, okA := release(a)
	y, okB := release(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}

	return false
}

func release(v string) (out [3]int, ok bool) {
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	parts := strings.Split(v, ".")
	if len(parts) != len(out) {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}

	return out, true
}
