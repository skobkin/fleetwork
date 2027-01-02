# Fleetwork v1: design

## Context

A developer who runs many coding agents (Claude Code, Codex) on several machines has no single place to see what each is doing. Fleetwork collects their plans and status and shows them live, self-hosted in Docker.

Findings that shaped the design:
- Built-in todo tools are off by default in both harnesses, so there is nothing to mirror. Agents report through our own MCP tools.
- Hooks in both harnesses report session identity and activity, can add reminders, and can block a stop once.

**Owner decisions**
- Hooks + MCP; sub-agent activity only (no sub-lists); moderate enforcement; history and cleanup in v1.
- The app has its own login with a static password hash from ENV (no Authelia). Fable audits auth once it is fully implemented.
- Name `fleetwork`, ENV prefix `FW_`, everything configurable through ENV, Docker first.
- The key page shows ready-to-paste setup commands for Claude and Codex.
- Remote: `ssh://git@git.skobk.in/skobkin/fleetwork.git`. MIT licence.
- The Docker image holds only the server. The client and plugin are published in Forgejo releases with GoReleaser.

**Later list:** notifications (browser/ntfy), first prompt as fallback goal, messages to agents, nested sub-agent lists, manual session delete.

**Success:** the overview can be trusted. A dead or forgotten agent never looks active, and reporting costs agents very little.

## Approaches considered

| Approach | Result |
|---|---|
| **Hooks + MCP** | **Chosen.** Shows every hooked session, even without a plan |
| MCP + skill only | Rejected: forgotten or crashed agents are missing or look active |
| Transcript collector | Rejected: no real plans to read, unstable formats |

## Design

### Model
The **session** is the main entity; plans are an optional part of it. SQLite tables: `machines`, `sessions`, `plans`, `items`, `subagents`, `events` (append-only, feeds the timeline), `ui_sessions`, `api_tokens`.

- **Session:** machine, harness, harness session ID, cwd, project, branch, model, state, timestamps. Unique per machine + harness + harness session ID, so one key can never touch or claim another machine's session. The cwd is where the session was started or last resumed, not where the agent has moved since, because the resume command goes there.
- **Machine:** name and its current key (lookup prefix and hash). A machine outlives its key: replacing a leaked key keeps its sessions, plans and history. Revoking the key ends the machine's open sessions; history stays until retention removes it.
- **Plan:** goal, reason, status (current or archived), timestamps. A session can have several over time; one is current.
- **Item:** server-assigned ID such as `p1.3` (plan 1, item 3; unique within the session), text, status (`pending`, `in_progress`, `blocked`, `done`, `cancelled`), note, timestamps for creation, first start, finish, last status change and last change.
- **Progress:** `done / (all - cancelled)` of the current plan.
- **Last change:** last plan or state change. Plain activity is stored and shown separately, so cards don't reshuffle every few seconds.
- **Project:** name of the main git checkout, so worktrees group with their repo; otherwise the cwd's base name. Like the cwd, it doesn't follow an agent that moves to another project. If Git does not answer in time, the session keeps the project and branch it had.

### Session state
| State | Set by |
|---|---|
| working | prompt submitted, tool started or finished, or a sub-agent still running |
| waiting | permission request, input dialog, `AskUserQuestion` |
| idle | stop, interrupt, stop failure, session start |
| quiet | was working, but no event for 15 min and nothing known to run |
| ended | session end, `FW_IDLE_END_HOURS` (default 4) idle or quiet, or 24 h waiting |

- **Silence** is measured from the last hook event the server received, by the server's clock.
- **Questions:** the session waits while any question is open: a permission request, an `AskUserQuestion` or a dialog, of the main agent or a sub-agent. Each is closed when its tool finishes or is denied, when its agent moves on to another tool (a call started at least 3 s later, since Claude reports nothing when you decline), or when its agent's turn or run ends; other tools finishing meanwhile change nothing. A sub-agent's question outlives the main agent's turns, because a background sub-agent may still need you. Session end, and a start other than compaction, close all.
- **Interrupts:** an interrupt, a stop failure or a new prompt ends the sub-agents the main agent is waiting for (those that started during a still-running `Agent` or `Task` call). Background sub-agents and their questions stay. A call cut off this way may still report its own end afterwards; that doesn't make the session or the sub-agent active again.
- **Long tool calls:** a running tool keeps the session "working" for up to 2 h. Hooks can't tell a long build from a killed machine.
- **Unconfirmed:** when a 2 h limit drops work (a tool, background tasks, a listed sub-agent) from a session that has been silent for 15 min or more, and nothing is left running, the session becomes quiet and unconfirmed, even if its turn had ended. A tool dropped for its age while other events keep coming doesn't count.
- **Background work:** if a turn ends while background tasks are still running, the session stays "working" and the stop is not blocked. Claude Code lists such tasks in its stop event; Codex doesn't, so there the session becomes idle. When the list is complete, running sub-agents it leaves out end at once, those in it are kept or added, and they are not counted a second time as tasks. Every sub-agent entry counts and is listed unless its status is plainly over (`completed`, `failed`, `killed`, `stopped`, `cancelled`). The list is incomplete while a workflow, a teammate or a task of an unknown type is not over, since the agents of these aren't named: no sub-agent is then ended by it. A left-out sub-agent stays if it was heard from after the stop was sent, or if a sub-agent that keeps running has an `Agent` or `Task` call in flight that started before it: Claude Code doesn't list a background agent's foreground agents. It isn't treated as listed, and the end of that call ends it.
- **Awaited reports:** when a listed sub-agent ends after the turn, a report follows, so the session stays working and is not finished until that turn is over. If no report comes, it turns quiet like any silent session with nothing known to run.
- **Background reports** arrive as prompts. During a turn one is only activity. After a turn it starts a new one, but keeps the command, the plan and the other sub-agents as they are.
- **Commands and plan mode:** the card shows the slash command of the last prompt, and whether the main agent is in plan mode. Codex doesn't say either.
- **Finished:** a session is finished when it is idle after a stop that went through, with no plan item open. A prompt, a report, a tool call of the main agent, an interrupt, a stop failure or a new start takes that back. So does a timeout that ends a sub-agent or drops a tool or background tasks, since that work's end was not seen. So does the end of a session and its reopening. Silence never sets it.
- **Late events:** each event carries the client's start time, and an older event never overwrites a newer state of the same agent (the main agent or one sub-agent). Their hooks run separately, so times of different agents are not compared. A session end counts even if it arrives late, unless a newer prompt or session start (not the one after compaction) has already come in.
- **Lost endings:** a sub-agent ends when it hands its report back (`SubagentHandback`), when the `Agent` call that spawned it returns as completed in the foreground, and when a stop's list leaves it out. One with no activity for 30 min counts as finished; if a stop listed it, or with a tool in flight, it gets the same 2 h as the main agent, and with an open question the same 24 h. A waiting session is unpinned after 4 h.
- **Reopening:** any new event reopens an ended session, except the end of a sub-agent, which can arrive while the session closes, and the late end of a call that was still running at a session end event. After a timeout, the end of such a call does reopen the session. Clear and fork create a new one.
- **Context:** after compaction or resume, the current plan is put back into the agent's context. It is framed as data recorded by Fleetwork, not instructions, and every value is a JSON string, so stored text can't end its quoting or start a line. Only open items are listed. The text stays within 8,000 bytes (the client cuts off at 8 KiB); items that don't fit are counted instead.

**Known limits**, because the harnesses send no event for these:
- Approving a permission request isn't reported, so the card shows waiting until that call finishes.
- With several parallel calls of the same tool, a question can stay open until the other call ends.
- Codex doesn't report its Plan mode, and its agent declines the plan tools there by itself.

#### Hook events (verified live on Claude Code 2.1.358 and Codex CLI 0.173.0)

| Event | Claude | Codex | Effect |
|---|---|---|---|
| `SessionStart` (`startup`, `resume`, `clear`, `compact`, `fork`) | yes | yes (`startup` and `resume` seen) | register, idle; `compact` keeps the current state; injects the instruction or current plan |
| `UserPromptSubmit` | yes | yes | working; new user turn, or a background report |
| `UserPromptExpansion` | yes | no | records the slash command; no state change |
| `PreToolUse` | yes | yes | working, tool in flight; `AskUserQuestion` sets waiting |
| `PostToolUse`, `PostToolUseFailure` | yes | `PostToolUse` only | working, tool finished; a handback or a completed foreground `Agent` call ends the sub-agent |
| `PermissionRequest` | yes | yes | waiting |
| `Notification` (`permission_prompt`, `elicitation_dialog`, `elicitation_url_dialog`, `agent_needs_input`) | documented | no | waiting |
| `SubagentStart`, `SubagentStop` | yes | yes | sub-agent list; an unknown `SubagentStop` is ignored (compaction sends one) |
| `Stop` | yes | yes | idle, or working if background tasks remain; lists background agents (Claude) |
| `StopFailure`, `Interrupt` | documented | `Interrupt` documented | idle |
| `SessionEnd` | yes | yes | ended |

- Session IDs survive resume and compaction in both. A fork gets a new ID.
- Sub-agent tool events carry the parent's `session_id` plus their own `agent_id` in both.
- Injected context reaches main agents and sub-agents in both, and a blocked stop is followed by one with `stop_hook_active: true`.
- "Documented" events were not triggered in the live test and must be handled tolerantly.

### MCP tools (`/mcp`, stateless streamable HTTP)
- **`plan_set`** `{goal, items:[{id?, text, status?, kind?}], reason?}`: creates or revises the plan.
  - **Revision** (at least one known item ID, plan not finished): known IDs keep their history; omitted unfinished items become `cancelled`; finished items stay as they are.
  - **New plan** (no known IDs, or the current plan is finished): the old plan is archived with its history, and any unfinished items in it become `cancelled`.
- **`plan_update`** `{updates?:[{id, status?, text?, note?, kind?}], add?:[{text, after_id?, kind?}], goal?}`: ticks or edits items and the goal. A changed goal counts as a revision. A goal for a finished plan is refused.
- **Item kind:** `research`, `design`, `code`, `test`, `review`, `docs` or `release`. Unknown values are ignored; revising an item without a kind keeps the old one.

Models invent IDs such as `1` and `2` on their first call (seen in both harnesses). Unknown IDs in `plan_set` are ignored and the server assigns its own; in `plan_update` they are an error that lists the valid IDs.

Both tools are marked read-only: they write only to the user's dashboard, never to the project, and without the hint Claude Code asks before each call in plan mode. With it, Claude Code may run the plan calls of one reply in parallel, so the `plan_update` description asks for a single call. The `plan_set` description and the skill tell agents to use them in plan mode, with planning steps as items.

Replies are one line (`4/9 done`) plus any new IDs. No tool lists or reads other sessions. Goal, item text, note, item count and sessions per key all have limits.

### Identity and isolation
A local `PreToolUse` hook, matching only our two tools, adds `session_id` and `agent_id` to the call and approves it. Without that, the first call would show a permission prompt, or be denied in headless runs. No other tool is ever approved this way.

- **Same path in both harnesses:** the hook's rewritten input reaches the server in Claude Code and Codex, including the sub-agent's ID.
- **Approval differs:** Claude Code accepts the hook's approval, also in headless runs. Codex ignores it and needs `default_tools_approval_mode = "approve"` for this MCP server, so the setup block sets it.
- **Registration:** every hook event carries full identity and creates the session if it is missing, so a missed session start or a plugin installed mid-session heals itself.
- The server rejects unknown sessions, and calls from sub-agents, so they can't overwrite the parent's plan.

### Hook client: `fleetwork-client` (Go)
Go instead of `sh` + `jq`: it is testable, shares types with the server, and needs nothing else installed. It uses only the standard library, to start fast, and `go4updates` to update itself.

- **Commands:** `configure` (saves URL and key to `~/.config/fleetwork/`, mode `0600`), `hook claude|codex`, `doctor`, `update`, `version`.
- **Distribution:** Forgejo releases, built by GoReleaser for Linux and macOS (amd64, arm64) with `checksums.txt`. The Machines page flags clients older than the server.
- **Updates:** every hook reply names the server's version. A client that is older starts an update to exactly that version, detached from the hook, so updating the server is what rolls out clients. It never downgrades, leaves development builds alone, and can be switched off per machine. The agent is not involved: a note would cost context and teach it to install software on a server's word.
  - The download is checked against `checksums.txt`, written beside the client and started once with `version`; only then is it renamed over the client. A failed or killed update leaves the old one working, so there is nothing to roll back.
  - A lock on the client's directory keeps updates apart. A state file holds back the next attempt for an hour, or a day after three failures in a row, and keeps the reason for `doctor`, in the client's own words: messages of the remote host could reach an agent.
  - The release address is fixed at build time. The machine key never goes there. Releases are not signed.
- **Privacy:** sends only an allowlist: event, IDs, cwd, project, branch, model, permission mode, tool-use ID, tool **name**, notification type, sub-agent type, number of background tasks, prompt ID, slash command name, the IDs of background and spawned agents, and flags saying that a prompt is a background report, that the list of agents is complete and that a spawned agent runs in the background. Never prompts, command arguments, tool inputs or outputs, or messages.
- **Cost:** every tool start and finish is sent, with its ID so parallel tools are tracked separately. Starts run in the background and don't delay the agent; a finish waits for the reply, because it can carry the reminder.
- **Failure:** 2 s limit, always exits 0. After a failure, routine tool events pause for 60 s. State changes and the hook for our own tools are always sent.
- **Checks:** `doctor` tests the connection, key, versions, hooks, and that the MCP server is named `fleetwork`, which the hooks depend on.
- **Safety:** A dead server or missing client never blocks an agent.

### Plugin
One plugin (`plugin/`) for both harnesses with the hooks and a short skill. Hooks do nothing, silently, if the client isn't installed. It does not include the MCP server, because you register that at user level with the key. Two ways to install, both described in `README.md` for Claude Code and Codex:

- **From Git over HTTPS (default):** add `https://git.skobk.in/skobkin/fleetwork.git` as a marketplace. Updates come through each harness's own update command. Claude needs the `.git` ending to recognise the address.
- **From a release:** `fleetwork-plugin_<version>.zip` is a complete local marketplace folder. Unpack it and add the folder. This suits pinned or offline installs, but each update is manual, and Codex has no documented way to install from an archive address.

### Enforcement
- **Session start:** a short instruction (under 150 tokens): plan multi-step work, tick as you go, skip Q&A.
- **Reminder:** once, after 8 tool calls by the main agent with no plan. Sub-agent calls don't count. It fires in plan mode too.
- **Note:** the first prompt after a finished plan says that the plan is still shown and asks for a new one for multi-step work. It takes the place of the reminder for the next task, in plan mode too.
- **Stop:** blocked at most once per user turn, if items are `in_progress`. Not when `stop_hook_active` is set, or sub-agents or background tasks are running. The message says to set the item to `done` or `blocked` and then stop, not to continue working, so an agent that is asking you a question doesn't carry on without the answer.
- **Sub-agents:** told at start not to use the plan tools.

### Web UI
- **Overview:** one card per session, in order of importance: state (with the kind of work while working or waiting) and project with branch, a link that covers the card; the goal; every item in progress with its running time, counted from when it last became in progress and stopped when the session ends (3 at most, then a count) and the progress of the plan; running sub-agents, machine, agent and last change. Without a current plan the goal line is the slash command or "No plan yet" ("No plan" once the session has ended), followed by the finished plan of the task before, if there is one. Waiting sessions are pinned on top. Sessions with no plan and fewer than 8 tool calls (scripted or trivial runs) sit in a group that is open until collapsed (remembered), and a "with plan only" filter hides all sessions without a plan. Group by machine, project, harness or none; filter by the same fields and state; sort by last change (default), start or progress. Search covers goals, with a switch for item text.
- **Kind of work:** "Planning" in plan mode, otherwise the kind of the first item in progress, otherwise "Reviewing" for a known review command, otherwise nothing.
- **Task list:** the progress bar is a button that lists the goal and all items. With a mouse it opens on hover (only when the mouse really moves, not when a card slides under it, and never over a list opened by keyboard), closes once the pointer is elsewhere, and a click pins it; keyboard focus opens it, and Esc closes it until the focus has left the bar; a finger or pen opens it as a sheet at the bottom of the screen. One list is open at a time.
- **Phones** (up to 44rem): one row of state counters, without those at zero, and a button that shows search, filters, grouping and sorting; it counts the active filters among them.
- **Details:** project, branch, goal and progress of the plan at the top; all plans in one section, the current one open under "Current plan" and each earlier one unfolding with its goal and progress, with per-item times, notes and struck-through cancelled items; sub-agents; a timeline that names items by their text; copyable, shell-quoted resume command.
- **Icons:** item statuses, session states and timeline entries each have their own shape, so colour is never the only difference.
- **Badges:** no plan (not in plan mode or during a command), left in progress (idle or quiet with an item in progress), bulk-ticked (3+ items finished within 5 s, not once a later prompt has made the plan a previous one). Cards show only "left in progress", as the goal line already says that there is no plan; the session page shows that and "bulk-ticked".
- **History:** ended sessions, deleted after `FW_RETENTION_DAYS` (default 30).
- **Machines:** add a machine, replace or revoke its key, or delete it; shows last use and client version. See below.
- **Deleting a machine** removes its row and, by cascade, its key, sessions and history, after a confirmation. Writes and sweeps under way count as revoked. Open pages drop the sessions at once.
- **Apps:** add an app by name, see its token once, and revoke it after a confirmation. See [Apps](#apps).
- **Logo:** in the header it leads to the overview.
- **Installable app:** a web app manifest, icons (rounded, maskable and Apple touch) and theme colours let a phone install the interface. No service worker, so no offline mode and no notifications. The API page has a link back, as an installed app has no back button.
- **Version notice:** the server writes its version into the page it serves (a `fleetwork-version` meta tag, which tells no more than the asset file names). The page compares it with the version the API reports, at load and again whenever the live connection comes up, and offers to reload if they differ; so it also notices that it is old itself, restored from the browser's cache or left on the login page over an update. A page without the tag, as under the development server, says nothing. It never reloads by itself, because a new key may be on screen.
- **Live updates:** WebSocket sends a snapshot, then changes; reconnects with backoff and shows connection status.
- Agent text is always rendered as plain text.

### Key page and setup commands
After you create a key, the page shows it once with copyable blocks, filled in from `FW_PUBLIC_URL`:

1. **Client:** link to the releases page, naming the server's version as the oldest to take; an optional checksum check; one block that installs, the same on Linux and macOS, and one that runs `fleetwork-client configure`.
2. **Claude Code:**
   ```
   claude mcp add --scope user --transport http fleetwork https://fw.domain.tld/mcp \
       --header "Authorization: Bearer YOUR_TOKEN"
   ```
   followed by the plugin install commands.
3. **Codex:** `codex mcp add` has no option for storing a key, only for naming an ENV variable. The page therefore shows a block to append to `~/.codex/config.toml`:
   ```toml
   [mcp_servers.fleetwork]
   url = "https://fw.domain.tld/mcp"
   http_headers = { "Authorization" = "Bearer YOUR_TOKEN" }
   default_tools_approval_mode = "approve"
   ```
   followed by the plugin install commands and a note that Codex asks you to approve the hooks.

Only `Bearer` is accepted. It is what the MCP specification uses; `token` is a GitHub/Gitea API habit that nothing here needs. The page notes that pasted commands leave the key in shell history.

### Auth
**User**
- `FW_PASSWORD_HASH` (Argon2id, standard PHC format) or `FW_PASSWORD_HASH_FILE`; the app refuses to start without one. `fleetwork hash-password` prints a correctly quoted `.env` line, because Compose would otherwise expand `$`. It refuses a password of fewer than 12 characters, since the login limits still allow about 28,800 guesses a day.
- Hashing uses 64 MiB per attempt, so only one login check runs at a time, and hashes with extreme parameters are refused at startup. This stops login floods from exhausting memory.
- Random session token in a `__Host-` cookie (HttpOnly, Secure, SameSite=Strict); only its hash is stored. Changing the password hash ends all sessions. Sessions end after 7 idle days or 30 days in total, both configurable; an open live connection counts as use.
- Login limits apply before a hashing slot is taken; proxy headers are trusted only from `FW_TRUSTED_PROXIES`, and one warning is logged when another peer sends `X-Forwarded-For`, because then everybody shares its address.
  - An address (IPv6: its /64) gets 5 failed logins per 15 min.
  - A successful login sets a device cookie, kept for a year and across logout (`__Host-`, HttpOnly, Secure, SameSite=Strict; only its hash is stored). A known device has its own 5 failures per 15 min instead of the address and overall limits, and gets the hashing slot first; once those are used up it counts as an unknown device, so a stolen cookie can't lock its browser out. The cookie never replaces the password. At most 20 devices are kept, least recently used dropped first. They are kept when the password hash changes, so the owner's browser still gets in when an attack is the reason for the change; all sessions end.
  - All unknown devices together get 300 failures per 15 min, a brake on guessing. During such an attack a **new** device can still be blocked; a known one can't. The limits are held in memory, so restarting the server clears them: that lets a new browser in.
- Origin checks on state-changing requests and the WebSocket. Logout or expiry closes open sockets.
- When `FW_PUBLIC_URL` is https, every response carries `Strict-Transport-Security` for one year, without `includeSubDomains` or `preload`.

**Agents**
- One random 256-bit key per machine, replaceable, shown once (response marked `no-store`), managed on the Machines page. `fleetwork keys list|revoke` covers emergencies.
- Stored as SHA-256 with a lookup prefix. Argon2 is for guessable passwords; on random keys it would only slow every hook event.
- The server looks keys up on every request without caching, so revocation is immediate, even from the command line.
- Machine keys work only on `/mcp` and `/hooks`; UI cookies and the tokens of [apps](#apps) work only under `/api`. Size and rate limits apply per key.
- One key must not be able to fill the disk:
  - A session keeps its 20 newest archived plans and 1,000 newest timeline events; older ones are deleted, plans with their items.
  - A key gets 20 MB of plan tool arguments and 1,000 new sessions a day, as token buckets in memory: a full day's amount at once, refilled over a day, and full again after a restart. Over budget, the plan tools say so in one sentence, and an event that would register a session gets 422, like one over the limit of open sessions: a fault of that event, so the client holds nothing back. Existing sessions keep reporting.
  - What remains, measured: about 2.4 MB for a session filled with hostile hook events and about 8 bytes stored per byte of plan arguments, so about 2.6 GB a day per key, kept for the retention time.
- Session IDs must match a strict character set, and paths must be absolute without control characters. The resume command is also shell-quoted, since you paste it into a terminal.
- Invisible format characters (Unicode category Cf, among them the bidirectional controls) are removed from plan texts, project and branch, and refused in machine names. A cwd with one is refused like a cwd with control characters, so no resume command is ever offered for it. The zero width joiner and non-joiner are kept, because languages and emoji need them.

#### Apps
A native app reads the sessions with an API token: `fwa_<prefix>_<secret>`, stored like a machine key, shown once and created on the Apps page.

- **Own tokens:** a machine key would let every agent machine read all sessions, and revoking it ends that machine's sessions. With the password, an app would hold the master secret, have full access and be signed out after 30 days.
- **Read-only:** a token opens `GET /api/v1/me`, `/sessions`, `/sessions/{id}` and `/ws`, which is all an app needs to show sessions. Everything else, the tokens and the API docs included, needs the login.
- **Which check:** one `Authorization` header with `Bearer` and an `fwa_` value means the token alone decides, with no fallback to the cookie. Any other request goes the cookie's way, so a proxy that adds its own `Authorization` header breaks nothing.
- **No Origin check** with a token: another site can make a browser send the cookie, but not the header. There is no CORS, so apps connect from native code.
- **Revoking** deletes the token. Requests fail at once. Open sockets close with 4401: at once from the web interface, within 30 s from `fleetwork tokens revoke`. On that an app checks its token with `/api/v1/me` and discards it only on a 401. 4401 is sent only for a token that is really gone: a database that can't be read or a shutdown never sends it.
- **Password change:** tokens stay valid until revoked, as machine keys do.
- **Rate and use:** each token has the machine keys' rate. Its last use is written at most once a minute, an open socket counts, and a failed write doesn't fail the request.
- **Left out:** expiry, scopes, replacing a token and a token in the URL. Revoking and adding covers replacement, and URLs end up in logs.
- **Compatibility:** releases may add to what a token can reach, so response schemas are open; apps ignore what they don't know. Before 1.0 a release may also remove or change things and lists that in `UPGRADE.md`, because the API is too young to freeze. README states the rule.

## Stack and practices

Go server binary with an embedded Preact + Zustand frontend, `modernc.org/sqlite`, `modelcontextprotocol/go-sdk` v1.9.1, `coder/websocket` v1.8.17, `golang.org/x/crypto`.

| Area | Follow |
|---|---|
| Project layout, Preact build, WebSocket hub, Woodpecker CI | `meshmap-lite` |
| Cookies, client IP behind proxies, rate limits (`internal/web/auth`, `internal/clientip`, `internal/web/ratelimit`) | `magnetico-web` |
| API docs: embedded Swagger UI behind login, and tests checking real responses against the OpenAPI file (`internal/web/apidocs`, `internal/oastest`) | `magnetico-web` |
| Strict CSP, hashed asset names, own CSS with dark/light theme variables instead of PicoCSS | `magnetico-web` |
| Dockerfile (pinned versions, cross-compiling, fixed non-root user), GoReleaser and release pipeline | `magnetico-web` |

- **Preact stays:** `magnetico-web` renders pages on the server, but live updates with grouping and filtering suit a client-side app better.
- **No `koanf`:** it earns its place when merging YAML and ENV. For flat ENV-only settings, one typed table is smaller. As in `magnetico-web`, unknown `FW_` variables stop startup, which catches typos.
- **Licence:** MIT. `magnetico-web` is AGPL, so its patterns are followed without copying code.

```
cmd/fleetwork/               serve, keys list|revoke, tokens list|revoke, hash-password
cmd/fleetwork-client/        configure, hook, doctor, update, version
internal/config, domain/     settings; state machine, plan diff, badges
internal/hookproto/          types shared by client and server
internal/hookclient/         allowlist, throttling, failure handling
internal/persistence/sqlite/ migrations and queries
internal/ingest/             hook events, enforcement replies
internal/mcpserver/          plan_set, plan_update
internal/auth/ui, auth/machinekey, auth/apitoken, auth/bearer, clientip/  login; keys; app tokens; limits
internal/api/http, api/ws/   REST under /api/v1, live hub
internal/apidocs, frontend/  OpenAPI, embedded assets
web/                         Preact app
plugin/                      hooks and skill for both harnesses
.claude-plugin/marketplace.json
.goreleaser.yaml, .woodpecker/  client and plugin archives; CI and release
```

## Verification

- **Backend and client:** `golangci-lint fmt` and `run`, `go vet`, `go test -race ./...`. Tests must cover:
  - state changes and timeouts with a fake clock; late and missing events; a long tool call
  - plan revision, a second task in one session, badges
  - registration after a server outage or a missed session start
  - key A can't touch key B's sessions, even with the same session ID; unknown sessions and sub-agent calls are rejected
  - login limits, cookie flags, Origin checks, session end after a password change
  - each enforcement rule, including the cases that must not block and sub-agent calls that must not count
  - the resume command with a hostile path and session ID
  - client: no prompt or tool content is ever sent, and it exits 0 when the server is down or slow (using recorded payloads)
- **Frontend:** typecheck, lint, tests and build in a `node` container.
- **End to end:** build the image, create two keys, follow the key page's own commands in temporary config directories, then run real Claude and Codex sessions. Check that cards appear and update live, waiting and idle states are right, a stop is blocked only once, resume keeps the plan, revoking a key works at once, and data survives a restart.
- **Release:** GoReleaser snapshot build without publishing; install the plugin in both harnesses from the resulting zip and from a local Git clone.
- **UI:** headless-browser screenshots of overview, details, history, machines and login.
