# Fleetwork v1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A self-hosted web app that shows the plans and live status of Claude Code and Codex agents across machines.

**Architecture:** One Go server: hooks post events to `/hooks/v1/event`, agents write plans through `/mcp`, both go through one `fleet.Service` that applies pure `domain` rules, stores in SQLite and notifies a WebSocket hub. A Preact app reads REST and the WebSocket. A small Go client, `fleetwork-client`, runs as the hook command on each machine.

**Tech Stack:** Go (`go 1.26.0`, `toolchain go1.27.5`), `modernc.org/sqlite` v1.64.0, `modelcontextprotocol/go-sdk` v1.9.1, `coder/websocket` v1.8.17, `golang.org/x/crypto` v0.62.0; Preact, Zustand, Vite, TypeScript, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-29-fleetwork-v1-design.md`. Read it first; it decides behaviour, this plan decides structure and names.

## Global Constraints

- Module path `fleetwork`. MIT licence. English comments. Conventional Commits.
- ENV only, prefix `FW_`; an unknown `FW_` variable stops startup. Secrets never appear in logs or errors.
- `fleetwork-client` uses only the standard library and `internal/hookproto`.
- No prompt text, tool input, tool output or assistant message ever leaves the client.
- Agent text is untrusted: plain-text rendering only, length limits everywhere.
- Limits: goal 300 characters, item text 200, note 500, reason 300, 100 items per plan, 200 open sessions per machine, request bodies 256 KiB, 20 requests/s per machine with a burst of 100.
- Time comes from an injected `clock func() time.Time`. Tests never sleep to wait for a timeout.
- Timeouts use server receive time. Client times only order events within one session.
- `magnetico-web` is AGPL: follow its patterns, never copy its code.
- Go checks: `golangci-lint fmt ./... && golangci-lint run ./... && go vet ./... && go test -race ./...`. Node runs only in a `node:24-alpine` container.

## Review Focus

1. Two hook processes of one session run at the same time (parallel tool calls): no lost tool count and no tool stuck in flight, whatever order they arrive in. Pinned in Tasks 2, 5 and 8.
2. A machine clock that is hours off, or that jumps back: sessions must still change state and time out. Pinned in Task 2.
3. The agent sends `plan_update` with a mix of valid and unknown IDs: nothing is applied and the error lists valid IDs. Pinned in Task 2.
4. The browser tab sleeps for hours, then wakes: it reconnects, takes a fresh snapshot and drops sessions that ended meanwhile. Pinned in Task 7.
5. The working directory is not a Git repository, was deleted, or has spaces, quotes or Unicode: the event is still sent and the resume command is still safe. Pinned in Tasks 7 and 8.

## Shared contracts

```go
// internal/hookproto
type Event struct {
    V               int       `json:"v"` // 1
    ClientVersion   string    `json:"client_version"`
    Harness         string    `json:"harness"` // "claude" | "codex"
    Event           string    `json:"event"`   // hook_event_name as sent by the harness
    At              time.Time `json:"at"`      // client start time
    SessionID       string    `json:"session_id"`
    AgentID         string    `json:"agent_id,omitempty"`
    AgentType       string    `json:"agent_type,omitempty"`
    CWD             string    `json:"cwd"`
    Project         string    `json:"project"`
    Branch          string    `json:"branch,omitempty"`
    Model           string    `json:"model,omitempty"`
    PermissionMode  string    `json:"permission_mode,omitempty"`
    Source          string    `json:"source,omitempty"`       // SessionStart
    Tool            string    `json:"tool,omitempty"`         // name only
    ToolUseID       string    `json:"tool_use_id,omitempty"`  // same characters as session IDs
    Notification    string    `json:"notification,omitempty"` // type only
    StopHookActive  bool      `json:"stop_hook_active,omitempty"`
    BackgroundTasks int       `json:"background_tasks,omitempty"`
}
type Reply struct {
    Context string `json:"context,omitempty"` // becomes additionalContext
    Block   string `json:"block,omitempty"`   // becomes a stop block with this reason
}
func (e Event) Validate() error // session/agent ID ^[A-Za-z0-9._:-]{1,128}$; cwd absolute, no control characters, max 4096
```

MCP stamp fields added by the client to tool input: `_fw_session`, `_fw_agent`, `_fw_harness`.

| Method and path | Auth | Body → result |
|---|---|---|
| `POST /hooks/v1/event` | machine key | `Event` → 200 `Reply` |
| `POST /mcp` | machine key | MCP streamable HTTP, stateless, JSON replies |
| `POST /api/v1/login` | none | `{password}` → 204 + cookie, 401, 429 + `Retry-After` |
| `POST /api/v1/logout` | UI | → 204 |
| `GET /api/v1/me` | UI | → `{version, public_url, retention_days}` |
| `GET /api/v1/sessions?scope=active\|history&before&limit` | UI | → `{sessions: Summary[], next_before}` |
| `GET /api/v1/sessions/{id}` | UI | → `Detail` |
| `GET /api/v1/machines` | UI | → `{machines: Machine[]}` |
| `POST /api/v1/machines` | UI | `{name}` → 201 `{machine, key}`, `no-store` |
| `POST /api/v1/machines/{id}/key` | UI | → 200 `{machine, key}`, `no-store`; replaces the key |
| `DELETE /api/v1/machines/{id}/key` | UI | → 204; revokes |
| `GET /api/v1/ws` | UI | WebSocket |
| `GET /api/`, `GET /api/v1/openapi.yaml` | UI | Swagger UI, document |
| `GET /healthz` | none | → 200 `ok` |

Errors are `application/problem+json` `{type, title, status, detail}`.

WebSocket messages (server to client only): `{type:"snapshot", server_time, sessions}`, `{type:"session", server_time, session}`, `{type:"session_removed", id}`, `{type:"machines_changed"}`, `{type:"ping", server_time}` (every 25 s to every client; the browser reconnects after 70 s without any message). The server closes with code 4401 when the UI session ends.

```ts
type Summary = {
  id: number; machine: {id: number; name: string}; harness: "claude"|"codex";
  harness_session_id: string; project: string; cwd: string; branch: string; model: string;
  state: "working"|"waiting"|"idle"|"quiet"|"ended"; unconfirmed: boolean; pinned: boolean;
  goal: string|null; counts: {total,done,in_progress,blocked,pending,cancelled: number};
  current_item: string|null; item_texts: string[];
  badges: ("no_plan"|"plan_complete"|"stale"|"bulk_ticked")[];
  tool: {name: string; started_at: string}|null; background_tasks: number;
  subagents: {id: string; type: string; started_at: string; ended_at: string|null}[]; // running only in Summary
  tool_calls: number; started_at: string; state_since: string; last_change_at: string; last_activity_at: string; ended_at: string|null;
}
type Item = {id,text,status,note: string; created_at, changed_at: string; started_at, finished_at: string|null}
type Plan = {id: number; goal: string; reason: string; revision: number; status: "current"|"archived"; created_at: string; archived_at: string|null; items: Item[]}
type Detail = Summary & {plans: Plan[]; events: {id: number; at: string; kind: string; data: Record<string,string>}[]} // all sub-agents; newest plan and event first
type Machine = {id: number; name: string; key_prefix: string|null; created_at: string; last_used_at: string|null; revoked_at: string|null; client_version: string|null; client_outdated: boolean; open_sessions: number}
```

`counts.total` excludes cancelled items.

---

## Part 2: core (sequential, one branch)

### Task 1: Scaffold, configuration and commands

**Files:** `go.mod`, `.golangci.yml`, `cmd/fleetwork/main.go`, `internal/config/config.go`, `internal/auth/ui/password.go`, `internal/buildinfo/buildinfo.go`, `internal/frontend/{frontend.go,dist/index.html}` (placeholder page, embedded) and tests.

**Produces:**
- `config.Load(environ []string) (config.Config, error)`
- `ui.HashPassword(pw string) (string, error)`, `ui.ParseHash(phc string) (ui.Hash, error)`, `(ui.Hash) Verify(pw string) bool`

| Variable | Default |
|---|---|
| `FW_PUBLIC_URL` | required; `https`, or `http` for a loopback host only |
| `FW_PASSWORD_HASH` / `FW_PASSWORD_HASH_FILE` | exactly one required |
| `FW_LISTEN_ADDR` | `:8080` |
| `FW_DB_PATH` | `/data/fleetwork.db` |
| `FW_TRUSTED_PROXIES` | empty; comma-separated CIDRs or addresses |
| `FW_RETENTION_DAYS` | `30` |
| `FW_IDLE_END_HOURS` | `4` |
| `FW_UI_SESSION_IDLE_DAYS`, `FW_UI_SESSION_MAX_DAYS` | `7`, `30` |
| `FW_LOG_LEVEL`, `FW_LOG_FORMAT` | `info`, `text` |

- [x] Tests: each default; each invalid value names the variable but never its value; unknown `FW_X` fails; both or neither hash variable fails; `http://example.com` fails and `http://127.0.0.1:8080` passes.
- [x] Tests: hash round trip; format `$argon2id$v=19$m=65536,t=3,p=4$…`; wrong password fails; `ParseHash` refuses other algorithms, `m` over 262144, `t` over 10, `p` over 16.
- [x] Implement, plus `fleetwork hash-password` (prompt without echo on a terminal, else one line from stdin; prints `FW_PASSWORD_HASH='…'`) and `fleetwork serve` (graceful shutdown, `/healthz`).
- [x] Run the Go checks, commit `feat: add configuration and password hashing`.

### Task 2: Domain rules

**Files:** `internal/hookproto/hookproto.go`, `internal/domain/{session,plan,badges,texts}.go` and tests.

**Produces:**
```go
type Session struct { /* spec fields */ State State; LastClientAt, LastEventAt, LastChangeAt time.Time; Tools []ToolInFlight; FinishedTools []string /* last 64 */; ToolCalls, CallsSincePlan, BackgroundTasks int; Reminded, BlockedThisTurn bool; Subagents []Subagent; Plan *Plan }
func ApplyEvent(s *Session, e hookproto.Event, now time.Time) (hookproto.Reply, []Change)
func Sweep(s *Session, now time.Time, idleEnd time.Duration) []Change
func SetPlan(s *Session, in SetPlanInput, now time.Time) (PlanResult, error)
func UpdatePlan(s *Session, in UpdatePlanInput, now time.Time) (PlanResult, error)
func Badges(s *Session, now time.Time) []Badge
func Unconfirmed(s *Session, now time.Time) bool
func Pinned(s *Session, now time.Time) bool
```
`ToolInFlight{ID, AgentID, Name string; StartedAt time.Time}` is a running tool (server time). The server counts finished main-agent calls from `PostToolUse` and `PostToolUseFailure` events. `Change{Kind string; Data map[string]string}` feeds the timeline. `PlanResult{Text string; Archived *Plan; Changes []Change}`.

Exact agent texts (`texts.go`):
- **Start:** `Fleetwork shows your work to the user. For multi-step work, call plan_set (goal + short items) before starting, then plan_update as items start and finish. Set an item to blocked when you need the user. Skip this for questions and trivial edits.`
- **Current plan** (after resume or compact): `Current Fleetwork plan "<goal>":` then one line per open item, `<id> [<status>] <text>`, then `Keep it updated with plan_update.`
- **Reminder:** `You are doing multi-step work without a Fleetwork plan. Call plan_set with the goal and remaining items, then continue.`
- **Stop:** `Fleetwork items still in progress: <ids>. Call plan_update to set each to done, or to blocked if it waits for the user or something else, then stop. Do not continue working because of this message.`
- **Sub-agent:** `Do not call the Fleetwork plan tools; the main agent owns the plan.`

- [x] Table tests for every row of the spec's event table, and for each: idle→working→waiting→working→idle→ended; reopening from ended; unknown events change only activity.
- [x] Tests for order: client times are compared per agent (main, and each sub-agent), so one agent's event never makes another's late; an event older than its agent's last one changes no state but counts activity and tool calls; a client clock 5 h behind from the first event works; a clock that jumps back more than 5 min is accepted as a new baseline.
- [x] Tests for `Sweep`: quiet at 15 min; tool in flight keeps working, unconfirmed at 15 min, quiet at 2 h; background tasks the same; sub-agent finished at 30 min; unpinned at 4 h waiting; ended at `idleEnd` idle or quiet and at 24 h waiting; never ended while a sub-agent runs.
- [x] Tests for enforcement: reminder exactly at 8 main-agent calls, once, re-armed after a finished plan and a new prompt, never in `plan` mode, never from or counting sub-agent events; block once per user turn, only with `in_progress`, not with `stop_hook_active`, running sub-agents or background tasks.
- [x] Tests for plans: IDs `p1.1`…; invented IDs ignored; revision keeps times and cancels omitted unfinished items only; new plan when finished or no known ID; second task archives the first unchanged; reworded goal with known IDs stays the same plan; mixed valid and unknown IDs in `UpdatePlan` change nothing and list valid IDs; every limit; replies `4/9 done`.
- [x] Tests for badges: thresholds 30 min, 3 items within 5 s, no plan, plan complete after new work.
- [x] Implement, run the Go checks, commit `feat: add session and plan rules`.

### Task 3: Storage and machine keys

**Files:** `internal/persistence/sqlite/{store,migrate,sessions,machines,uisessions}.go`, `migrations/0001_init.sql`, `internal/auth/machinekey/key.go` and tests; `cmd/fleetwork/keys.go`.

**Produces:**
```go
func Open(ctx context.Context, path string) (*Store, error) // WAL, busy_timeout 5s, foreign_keys on
func (s *Store) WithSession(ctx, machineID int64, harness, harnessSessionID string, create bool, fn func(*domain.Session) ([]domain.Change, error)) (int64, error) // one write transaction; ErrUnknownSession, ErrTooManySessions
func (s *Store) ActiveSessions(ctx) ([]SessionRecord, error)
func (s *Store) History(ctx, before int64, limit int) ([]SessionRecord, error)
func (s *Store) Session(ctx, id int64) (SessionDetail, error) // ErrNotFound
func (s *Store) DeleteEndedBefore(ctx, t time.Time) ([]int64, error)
func (s *Store) CreateMachine / ReplaceKey / RevokeKey / Machines / MachineByKeyPrefix / TouchMachine
func (s *Store) CreateUISession / UISession / TouchUISession / DeleteUISession / DeleteUISessionsExceptFingerprint
machinekey.Generate() (key, prefix string, hash [32]byte, err error) // "fw_" + 8-character prefix + "_" + base64url(32 bytes)
machinekey.Split(key string) (prefix string, hash [32]byte, ok bool)
```

- [x] Tests: session round trip; the same harness session ID under two machines gives two sessions; key replacement keeps sessions; revocation ends open sessions; retention deletes children too; reopening the file keeps data; two concurrent `WithSession` calls lose nothing (`-race`).
- [x] `fleetwork keys list` and `keys revoke <machine>`, with a test that a second `Store` on the same file sees the revocation at once.
- [x] Implement, run the Go checks, commit `feat: add storage and machine keys`.

### Task 4: Router and contract files

**Files:** `internal/api/http/{router,problem,limits}.go`, `internal/clientip/clientip.go`, `internal/apidocs/openapi.yaml`, `internal/contract/{dto.go,testdata/*.json}` and tests.

**Produces:**
- `contract.Summary`, `Detail`, `Plan`, `Item`, `Machine`, `WSMessage`; `contract.FromSession(rec, now) Summary`
- `httpapi.NewRouter(httpapi.Deps) http.Handler` with `Deps{RequireUI, RequireMachine func(http.Handler) http.Handler; Login, Logout, API, WS, Hooks, MCP, Docs, Frontend http.Handler}`; a nil handler returns 501
- `httpapi.MachineFrom(ctx) (id int64, ok bool)`, `httpapi.WithMachine(ctx, id)`, `httpapi.WriteProblem(w, status, detail)`
- `clientip.Resolve(r *http.Request, trusted []netip.Prefix) netip.Addr`

- [x] Golden fixtures: every WebSocket message, a `Summary` for each state, one `Detail`, `Event` and `Reply` examples. A Go test marshals the types and compares; the frontend and client test against the same files.
- [x] Tests: security headers (`default-src 'self'`, `frame-ancestors 'none'`, `nosniff`, `Referrer-Policy: same-origin`); 256 KiB limit; every route in the OpenAPI file exists in the router and the reverse; `clientip` ignores forwarding headers from untrusted peers and reads the chain from the right.
- [x] Implement, run the Go checks, commit `feat: add router and API contract`.

---

## Part 3: parallel parts (separate worktrees from the end of Part 2)

### Task 5 (A): Agent side

**Files:** `internal/fleet/{service,sweeper}.go`, `internal/auth/machinekey/middleware.go`, `internal/ingest/handler.go`, `internal/mcpserver/server.go` and tests.

**Produces:**
```go
fleet.New(store *sqlite.Store, cfg fleet.Config, clock func() time.Time, notify fleet.Notifier) *Service
type Notifier interface { SessionChanged(id int64); SessionsRemoved(ids []int64); MachinesChanged() }
(*Service) HandleEvent(ctx, machineID int64, e hookproto.Event) (hookproto.Reply, error)
(*Service) SetPlan / UpdatePlan(ctx, machineID int64, id Identity, in …) (string, error) // Identity{Harness, SessionID, AgentID}
(*Service) Run(ctx) error // sweep every 30 s, retention every hour
```

- [x] Middleware tests: only `Bearer`; missing, malformed, wrong and revoked keys give the same 401; rate limit gives 429; no key text in logs.
- [x] Service tests: registration by any event; machine B can't change machine A's session with the same ID; unknown session and any `_fw_agent` are rejected with a clear message; two parallel events keep both tool counts; notifier called once per change.
- [x] MCP tests through the SDK client: only the two tools exist; stamp fields are not in the published schema but are accepted; `tools/call` without a stamp returns an error telling the agent the plugin isn't active; stateless calls work without a session header.
- [x] Check that Claude Code can load the tools without a tool search step; if a documented server-side or config option exists, use it and note it in the setup block.
- [x] Implement, run the Go checks, commit in logical steps.

### Task 6 (B): User side

**Files:** `internal/auth/ui/{sessions,middleware,login,limiter}.go`, `internal/api/http/{sessions,machines,me}.go`, `internal/api/ws/hub.go`, `internal/apidocs/{docs.go,swagger/}`, `internal/oastest/` and tests.

**Produces:** `ui.New(store, cfg, clock) *Auth` with `Login`, `Logout` handlers, `Require` middleware and `Watch(token) <-chan struct{}` (closed on logout or expiry); `ws.NewHub(…)` implementing `fleet.Notifier`.

- [x] Login tests: 5 failures per client address per 15 min, then 429 with `Retry-After`; 300 per 15 min over all unknown devices; a known device cookie has its own 5 and goes first (see the spec); the limit applies before hashing; one hash at a time, waiting at most 5 s, then 503; a correct login resets the address.
- [x] Session tests: cookie `__Host-fleetwork` with `Secure`, `HttpOnly`, `SameSite=Strict`, `Path=/` (`fleetwork` without `Secure` only for loopback `http`); only the SHA-256 is stored; idle and absolute expiry; a new password hash removes all sessions at startup.
- [x] Origin tests: state-changing requests and the WebSocket need `Origin` equal to `FW_PUBLIC_URL`; missing or foreign gives 403.
- [x] REST tests for each endpoint, with `oastest` checking every response against the OpenAPI file; key responses are `no-store`; history pages do not repeat or skip.
- [x] Hub tests: snapshot first, then changes; no change lost between snapshot and subscription; a slow client is dropped; the socket closes on logout and expiry; client messages close the socket.
- [x] Swagger UI: vendor `swagger-ui-dist` with its licence and notice; its page may add only `img-src data:` to the CSP.
- [x] Implement, run the Go checks, commit in logical steps.

### Task 7 (C): Frontend

**Files:** `web/` (Vite, Preact, Zustand, TypeScript, ESLint, Stylelint, Vitest). The build writes `internal/frontend/dist`, which is committed only as the placeholder page.

Use the `frontend-design` skill. Dense and calm; state is the strongest signal and never shown by colour alone; dark and light themes; keyboard usable; works at 360 px width.

**Structure:** `src/api/{client,ws,types}.ts`, `src/stores/{session,fleet,prefs}.ts`, `src/lib/{group,filter,sort,time,shell,setup}.ts`, `src/pages/{Login,Overview,Details,History,Machines}.tsx`, `src/components/`.

- [x] Type tests: the shared JSON fixtures parse as the declared types.
- [x] Store tests: snapshot replaces everything; updates and removals; reconnect with backoff 1 s to 30 s with jitter; on wake or reconnect a fresh snapshot drops ended sessions; a 401 leads to the login page.
- [x] `group`, `filter`, `sort` tests: groups machine, project, harness, none; pinned first; default `last_change_at` descending; goal search, item text only with the switch on; minor sessions (no plan, under 8 tool calls) collapsed; "with plan only".
- [x] `shell` tests: `cd '<cwd>' && claude --resume <id>` and `codex resume <id>`; paths with spaces, `'`, `$()`, newlines and a leading `-`; an ID outside the allowed characters gives no command.
- [x] `setup` tests: exact Claude command and Codex TOML from the spec with URL and key filled in, `claude plugin marketplace add https://git.skobk.in/skobkin/fleetwork.git`, `claude plugin install fleetwork@fleetwork`, `codex plugin marketplace add …`, `codex plugin add fleetwork@fleetwork`.
- [x] Component tests: agent text containing HTML shows as text; the key disappears after leaving the page; preferences survive a reload.
- [x] Run lint, typecheck, tests and build in the container; commit in logical steps.

### Task 8 (D): Hook client and plugin

**Files:** `cmd/fleetwork-client/main.go`, `internal/hookclient/{run,parse,state,output,git,configure,doctor}.go`, `internal/hookclient/testdata/` (exists), `plugin/{.claude-plugin/plugin.json,.codex-plugin/plugin.json,hooks/claude.json,hooks/codex.json,skills/fleetwork/SKILL.md}`, `.claude-plugin/marketplace.json` and tests.

**Produces:** `hookclient.Run(ctx, harness string, stdin io.Reader, stdout io.Writer, env Env) int`, always 0.

- Config in `$XDG_CONFIG_HOME/fleetwork/client.json`, mode `0600`; the only client state is the shared 60 s failure pause, in `$XDG_STATE_HOME/fleetwork/`.
- `configure --url … --key …` (`--key -` reads stdin).
- Hook command: `exec /bin/sh -c 'exec 2>/dev/null; trap "exit 0" EXIT; set -f; IFS=:; c="$HOME/.local/bin/fleetwork-client"; for d in $PATH; do case $d in /*) if [ -f "$d/fleetwork-client" ] && [ -x "$d/fleetwork-client" ]; then c="$d/fleetwork-client"; break; fi ;; esac; done; case $c in /*) [ -x "$c" ] && "$c" hook claude ;; esac; exit 0'`. No `exec` of the client: a client that dies must not reach the harness as exit code 2, which means "block". The leading `exec` keeps the harness's own shell from forking before the trap is set, and `/bin/sh` keeps a relative `PATH` entry from supplying the shell. Only absolute `PATH` entries are searched, as a relative one would pick up a file of the repository; `command -v` is not used, because bash as `sh` reports such a file with an absolute path. The fallback is run only if it is absolute too, so that a relative `HOME` picks nothing.

- [x] Privacy test: for every recorded payload, the request body has only `Event` fields and never contains `SECRET-CONTENT`, tool input or output values.
- [x] Output tests per harness: context, stop block, and for the two plan tools (`mcp__fleetwork__plan_set`, `mcp__fleetwork__plan_update`) the full original input plus stamp fields and `permissionDecision: "allow"`; nothing for any other tool, whatever the server replies.
- [x] Delivery tests: every tool start and finish is sent, with its tool-use ID; parallel processes share the failure pause safely.
- [x] `PreToolUse` hooks are `async: true`, except the one matching the two plan tools.
- [x] Failure tests: server down, slow (over 2 s), 401, 500, invalid JSON, missing config, unreadable state directory, invalid stdin: exit 0, no output, within 2.5 s; 60 s pause for routine events only; the plan-tool stamp is still written when the server is down.
- [x] Git tests: main checkout, linked worktree (project is the main checkout's name), no repository, deleted directory, spaces and Unicode; Git calls limited to 500 ms.
- [x] `doctor` checks: config, file mode, connection, key, versions, plugin hooks, MCP server named `fleetwork`; exit 1 on a problem and never prints the key.
- [x] `claude plugin validate` passes. Skill under 60 lines: when to plan, item size, statuses, replanning, blocked, sub-agents.
- [x] Implement, run the Go checks, commit in logical steps.

---

## Part 4: Integration

### Task 9: Wiring, packaging and documentation

**Files:** `internal/app/app.go`, `Dockerfile`, `.dockerignore`, `docker-compose.example.yml`, `.env.dist`, `.goreleaser.yaml`, `.woodpecker/{ci,release}.yaml`, `AGENTS.md`, `CLAUDE.md` (points to `AGENTS.md`), `README.md`.

- [x] Wire everything in `internal/app`; an in-process test covers login, machine creation, a hook event, `plan_set`, the WebSocket update and key revocation.
- [ ] Dockerfile: Node build, Go build, final Alpine with the server only, uid 10001, `/data`, healthcheck on `/healthz`.
- [ ] GoReleaser: `fleetwork-client` for linux and darwin, amd64 and arm64, `checksums.txt`, and `fleetwork-plugin_<version>.zip` holding the marketplace folder. Check with a snapshot build.
- [ ] CI in the style of the reference repositories: format, lint, vet, race tests, frontend checks, builds; release on tags to Forgejo, Docker Hub and GHCR.
- [ ] README: what it is, deployment with Compose and Traefik, every variable, and for both Claude Code and Codex: client, MCP and plugin from Git and from a release zip, update, removal, troubleshooting with `doctor`.
- [ ] End-to-end run from the spec's Verification section; commit in logical steps.

Then: Fable auth audit, final `/code-review --fix`, delivery.
