# Fleetwork [![build status](https://ci.skobk.in/api/badges/skobkin/fleetwork/status.svg?events=push%2Ctag)](https://ci.skobk.in/repos/skobkin/fleetwork)

A self-hosted dashboard for coding agents. Claude Code and Codex sessions on all
your machines appear as cards with their plan, progress and state (working,
waiting for you, idle, quiet or ended), updated live.

It has three parts:

- **Server:** one Go binary with the web interface built in, shipped as a
  container image. It keeps its data in SQLite and has a single user.
- **Client:** `fleetwork-client`, a small program on each machine that runs your
  agents. The harness hooks call it.
- **Plugin:** the hooks and a short skill for Claude Code and Codex.

Agents write their plans with two MCP tools, `plan_set` and `plan_update`, which
the server offers at `/mcp`. Your own apps can read the sessions too, see
[Apps and the API](#apps-and-the-api).

The client runs on Linux and macOS (amd64 and arm64). The setup steps below were
checked with Claude Code 2.1.358 and Codex CLI 0.173.0.

## Deploying the server

The [`fleetwork` stack](https://git.skobk.in/skobkin/docker-stacks/src/branch/master/fleetwork)
in the `docker-stacks` repository is a complete example for Docker Compose, with
or without Traefik. Its README covers the setup, backups and upgrades.

For a setup of your own:

- The image is `skobkin/fleetwork`, also published as
  `ghcr.io/skobkin/fleetwork`. Its tags are the release versions, such as
  `0.1.0`, and `latest`.
- The server listens on port 8080. Put an HTTPS reverse proxy with WebSocket
  forwarding in front of it.
- The container runs as uid 10001 and keeps its database in `/data`. A named
  volume works as it is; give a bind-mounted directory to `10001:10001` first. To
  back it up, stop the container and copy the whole directory.
- Set at least `FW_PUBLIC_URL`, [`FW_PASSWORD_HASH`](#password-hash) and, behind a
  proxy, [`FW_TRUSTED_PROXIES`](#trusted-proxies). See [all variables](#variables).

Once it runs, open your `FW_PUBLIC_URL`, sign in, and add a machine on the
Machines page.

To build the image yourself, run
`docker build --build-arg VERSION=0.1.0 -t fleetwork:local .` in a checkout of the
release tag. The version is what the web interface names as the oldest client to
take, and how an open page notices an update.

### Host name

Give Fleetwork a host name of its own, such as `fleetwork.example.com`. Over
HTTPS the server sends `Strict-Transport-Security`, after which browsers insist
on `https` for every port of that host name for a year. Other services on the
same name that speak plain `http` would stop loading.

### Trusted proxies

The server believes the `X-Forwarded-For` header of the addresses in
`FW_TRUSTED_PROXIES`, and limits failed logins by the address it names. Trust
only your proxy: if you trust the whole subnet of a shared network, any other
container on it can fake the header and get around the limits.

With Traefik in Docker, either give it and Fleetwork a network of their own:

```sh
docker network create fleetwork-proxy
docker network connect fleetwork-proxy traefik
docker network inspect fleetwork-proxy \
    --format '{{range $i, $c := .IPAM.Config}}{{if $i}},{{end}}{{$c.Subnet}}{{end}}'
```

Then attach Fleetwork to that network too (in the example stack, set
`TRAEFIK_NETWORK=fleetwork-proxy` in `.env`) and put the printed subnet into
`FW_TRUSTED_PROXIES`. Recreating the Traefik container drops a connection made by
hand, so add the network to Traefik's own Compose file as well.

Or give Traefik a fixed address on the shared network (`ipv4_address` in its
Compose file) and set `FW_TRUSTED_PROXIES` to that address alone.

### Password hash

The password needs at least 12 characters. Apart from the
[tokens of your apps](#apps-and-the-api), which only read, it is the only thing
that protects the dashboard, so generate a random one and keep it in a password
manager:

```sh
openssl rand -base64 18
```

Then make its hash:

```sh
docker run --rm -it skobkin/fleetwork hash-password
```

It asks for a password and prints a line such as:

```
FW_PASSWORD_HASH='$argon2id$v=19$m=65536,t=3,p=4$...'
```

Put the whole line into the `.env` file of your Compose project. **Keep the
single quotes.** Without them Compose treats the `$` signs as variables and the
server gets a broken hash.

Instead of the variable, `FW_PASSWORD_HASH_FILE` can name a mounted file that
holds either the line or the bare hash, readable by uid 10001. Changing the
password ends all browser sessions. Known devices stay remembered, and the
[tokens of your apps](#apps-and-the-api) stay valid until you revoke them.

### Signing in

Failed logins are limited per 15 minutes:

- A browser that has signed in before is a known device, remembered by a cookie
  for a year, also after you sign out. It has its own 5 failures. The cookie
  never replaces the password, and at most 20 devices are kept.
- Any other browser is limited to 5 failures per address (per /64 for IPv6).
  A known device that used up its own 5 is treated this way too.
- All unknown devices together get 300 failures, which slows down guessing from
  many addresses.

During such an attack a **new** browser can be refused even with the right
password, while known ones still get in. If that locks you out, use a browser
that has signed in before, or restart the server
(`docker compose restart fleetwork`), which clears the limits. An ongoing attack
fills them again, so sign in right away, or block it at your proxy.

### Variables

The server is configured by environment variables only. An unknown `FW_` variable
stops it at startup, and an empty value counts as unset.

| Variable | Default | Meaning |
|---|---|---|
| `FW_PUBLIC_URL` | required | Address you open in the browser, such as `https://fleetwork.example.com`, without a path. `http` is accepted for loopback addresses only. See [host name](#host-name). |
| `FW_PASSWORD_HASH` | one of the two is required | Argon2id hash of the password. |
| `FW_PASSWORD_HASH_FILE` | one of the two is required | File holding the hash. |
| `FW_LISTEN_ADDR` | `:8080` | Listen address, `host:port` or `:port`. |
| `FW_DB_PATH` | `/data/fleetwork.db` | SQLite database file. |
| `FW_TRUSTED_PROXIES` | empty | Comma-separated addresses or CIDR ranges of reverse proxies whose `X-Forwarded-For` is believed. See [trusted proxies](#trusted-proxies). |
| `FW_RETENTION_DAYS` | `30` | Days an ended session stays in the history. |
| `FW_IDLE_END_HOURS` | `4` | Hours without a signal after which an idle or quiet session is ended. |
| `FW_UI_SESSION_IDLE_DAYS` | `7` | A browser login ends after this many days without use; an open live page counts as use. |
| `FW_UI_SESSION_MAX_DAYS` | `30` | A browser login ends after this many days in any case. |
| `FW_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `FW_LOG_FORMAT` | `text` | `text` or `json`. |

Set `FW_TRUSTED_PROXIES` behind a proxy. Without it every visitor has the
proxy's address, so 5 failed logins by anyone block all unknown devices. The
server logs a warning when this happens to be the case.

### Machines and keys

Each machine has its own key, created on the Machines page and shown once, along
with ready-to-paste setup commands. In an emergency the server's command line can
list and revoke them:

```sh
docker compose exec fleetwork fleetwork keys list
docker compose exec fleetwork fleetwork keys revoke <machine name or id>
```

Revoking a key ends the machine's open sessions and keeps their history.
"Delete machine" on the Machines page removes the machine, its key and all its
sessions, the history included. It can't be undone.

The [tokens of apps](#apps-and-the-api) have the same kind of commands:

```sh
docker compose exec fleetwork fleetwork tokens list
docker compose exec fleetwork fleetwork tokens revoke <name or id>
```

A token revoked this way is refused at once, and its open connections close
within 30 seconds.

## On your phone

The web interface can be installed as an app: open it in the phone's browser and
choose "Install app" or "Add to Home Screen" in the browser's menu.

- It needs HTTPS.
- On Android, Chrome has the app package built by a cloud service of Google,
  which probably learns the address, name and icon of your server.
- On iOS, sign in again inside the app.
- Install it again after you change the host name.
- Some browsers only add a shortcut that opens in the browser.

There are no notifications and no offline mode.

## Apps and the API

An app of your own can read your sessions with an API token. Add the app by name
on the Apps page; its token, which starts with `fwa_`, is shown once. Revoke it
there when you don't need it any more, or from the
[server's command line](#machines-and-keys). A machine key doesn't work in its
place.

A token can only read these:

- `GET /api/v1/sessions`: the active sessions, or ended ones with
  `?scope=history`
- `GET /api/v1/sessions/{id}`: one session with its plans, sub-agents and timeline
- `GET /api/v1/me`: the server's version and settings
- `GET /api/v1/ws`: live updates over a WebSocket

Send it in the header `Authorization: Bearer YOUR_TOKEN`. For a try with `curl`,
which here reads the header from standard input, so that the token shows up in no
process list:

```sh
printf 'Authorization: Bearer %s\n' YOUR_TOKEN | curl -H @- https://fleetwork.example.com/api/v1/sessions
```

Requests must come from native code. JavaScript in a webview or on another site
can't use a token: the server allows no cross-origin requests, and a browser's
WebSocket can't send the header.

The OpenAPI document describes all of this. Read it at `/api/` on your server, in
a browser where you are signed in; a token doesn't open it.

### Live updates

The WebSocket first sends a `snapshot` of the active sessions, then the changes:
`session` for a new or changed one, and `session_removed`, with only its `id`,
for an ended or deleted one. Messages carry the summary of a session, as the list
does, so an app that shows all plans or the timeline fetches `/sessions/{id}`
again. Ignore `machines_changed`, which is for the web interface.

A `ping` arrives at least every 25 seconds. The server only listens to control
frames and closes a connection that sends data. After a lost connection,
reconnect and you get a new snapshot. Wait longer after each failure, and treat a
long silence as a lost connection, since a dead network path closes nothing. The
web interface waits about 1 second, doubling up to 30, and gives up after 70
seconds of silence.

### Errors

- `429`: too many requests with this token. Wait as long as `Retry-After` says.
- `401`, or close code `4401` on the WebSocket: call `/api/v1/me`. Only a `401`
  from there means that the token is no longer valid. Other routes under `/api`
  ignore a token and answer `401`, or `403` where the Origin is checked first.

### Compatibility

This covers what a token can reach: the endpoints above and the messages of the
WebSocket.

- Any release may add endpoints, optional parameters, response fields, enum
  values, WebSocket message types and event kinds. Apps must ignore what they
  don't know, and show a session with an unknown `state` rather than drop it.
- Before 1.0, a 0.x release may also remove or change things.
  [UPGRADE.md](UPGRADE.md) lists every such change under "API changes".
  `version` in `/api/v1/me` tells an app which server it talks to.
- What holds from 1.0 on is decided then. The other endpoints, `/hooks` and
  `/mcp` carry no promise to apps.

The token is opaque: don't rely on its form.

## Installing on a machine

Create a key for the machine first. Below, `https://fleetwork.example.com` and
`YOUR_KEY` stand for your server and that key; the page that shows a new key has
them filled in. Pasted commands leave the key in your shell history.
The client gets the key on standard input, so it shows up in no process list.
`claude mcp add` has no other way to take the header than as an argument: while
it runs, other users of the machine can see the key in the process list. On a
shared machine, check who is logged in first.

Claude Code and Codex use the same client, so install it once.

### The client

Download the client from the
[releases page](https://git.skobk.in/skobkin/fleetwork/releases): your server's
version or newer. Take the archive for your system into an empty folder. It is
`fleetwork-client_<version>_<os>_<arch>.tar.gz`, where `<os>` is `linux` or
`darwin` (macOS) and `<arch>` is `amd64` or `arm64`.

The git host has a bot check that may refuse `curl` downloads of release files.
If that happens, download them in a browser. The client's own updates get
through.

<details>
<summary>Check the download first (optional)</summary>

Download `checksums.txt` into the same folder and run there, on Linux:

```sh
sha256sum --check --ignore-missing checksums.txt
```

On macOS:

```sh
shasum -a 256 --check --ignore-missing checksums.txt
```

Nothing stops the installation if this check fails, so run it first and stop if
it reports a mismatch.

</details>

Install it, with the same commands on Linux and macOS, in that folder:

```sh
mkdir -p ~/.local/bin &&
tar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client
```

Then give it your server's address and the key:

```sh
printf '%s\n' YOUR_KEY | ~/.local/bin/fleetwork-client configure --url https://fleetwork.example.com --key -
```

The hooks find the client in an absolute `PATH` entry or at
`~/.local/bin/fleetwork-client`. `--key -` makes the client read the key from
standard input, and `printf` is built into the shell. The client saves both
values to `~/.config/fleetwork/client.json`, readable by you only.

## Claude Code

### 1. Client

[Install the client](#the-client).

### 2. MCP server

```sh
claude mcp add --scope user --transport http fleetwork https://fleetwork.example.com/mcp \
    --header "Authorization: Bearer YOUR_KEY"
```

The server must be named `fleetwork`, because the hooks match the tool names.
Only the `Bearer` scheme works.

### 3. Plugin

Choose one source.

**From Git** (recommended; the `.git` ending is required, without it Claude Code
does not treat the address as a repository):

```sh
claude plugin marketplace add https://git.skobk.in/skobkin/fleetwork.git
claude plugin install fleetwork@fleetwork
```

**From a release:** download `fleetwork-plugin_<version>.zip` (you can check it
against `checksums.txt` as above), then unpack it into a folder that stays where
it is, because Claude Code reads the plugin from it:

```sh
mkdir -p ~/.local/share/fleetwork-plugin &&
unzip -o fleetwork-plugin_*.zip -d ~/.local/share/fleetwork-plugin
claude plugin marketplace add ~/.local/share/fleetwork-plugin
claude plugin install fleetwork@fleetwork
```

Start a new Claude Code session afterwards.

## Codex

### 1. Client

[Install the client](#the-client).

### 2. MCP server

`codex mcp add` has no option for storing a key, so add this to
`~/.codex/config.toml`:

```toml
[mcp_servers.fleetwork]
url = "https://fleetwork.example.com/mcp"
http_headers = { "Authorization" = "Bearer YOUR_KEY" }
default_tools_approval_mode = "approve"
```

The file now holds the key, so keep it to yourself:

```sh
chmod 600 ~/.codex/config.toml
```

The server must be named `fleetwork`, and only the `Bearer` scheme works.
`default_tools_approval_mode = "approve"` is needed for the two plan tools to run
without asking.

### 3. Plugin

Choose one source.

**From Git** (recommended):

```sh
codex plugin marketplace add https://git.skobk.in/skobkin/fleetwork.git
codex plugin add fleetwork@fleetwork
```

**From a release:** download `fleetwork-plugin_<version>.zip`, then:

```sh
mkdir -p ~/.local/share/fleetwork-plugin &&
unzip -o fleetwork-plugin_*.zip -d ~/.local/share/fleetwork-plugin
codex plugin marketplace add ~/.local/share/fleetwork-plugin
codex plugin add fleetwork@fleetwork
```

### 4. Approve the hooks

Open Codex, run `/hooks` and approve the hooks of fleetwork. Until then nothing
is reported. Codex asks again after a plugin update changes them, so check
`/hooks` after every update.

## Updating

Update the server first; the clients follow by themselves. The Machines page flags
clients older than the server. Read [UPGRADE.md](UPGRADE.md) first: it lists what
a new version asks of you.

**Client:** from 0.2.0 on, a client older than the server updates itself to the
server's version in the background, the next time an agent works on that machine.
It never goes back to an older version. The agent doesn't wait and isn't told.
After a failure it tries again an hour later, and from the third failure in a row
once a day.

To update at once, or to see why it doesn't work:

```sh
~/.local/bin/fleetwork-client update
```

To turn automatic updates off on a machine (`on` turns them on again):

```sh
~/.local/bin/fleetwork-client configure --auto-update off
```

The download comes from this repository's releases and must match `checksums.txt`.
The new client is started once as a test and only then takes the old one's place,
so a failed update leaves the old one working. The client must be able to write
to its own directory. Builds without a plain version such as `0.2.0` are left
alone.

A client older than 0.2.0 can't do this. Update it by hand: download the new
archive into an empty folder, check it if you like ([as above](#the-client)), and
run there:

```sh
tar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client
```

The configuration stays.

**Plugin from Git:**

```sh
# Claude Code
claude plugin marketplace update fleetwork
claude plugin update fleetwork@fleetwork
# Codex
codex plugin marketplace upgrade fleetwork
```

**Plugin from a release:** unpack the new zip over the old folder with
`unzip -o fleetwork-plugin_<version>.zip -d ~/.local/share/fleetwork-plugin`, then:

```sh
# Claude Code
claude plugin marketplace update fleetwork
claude plugin update fleetwork@fleetwork
# Codex
codex plugin add fleetwork@fleetwork
```

Restart running sessions, and approve the hooks again in Codex (`/hooks`).

## Replacing a key

Use "Replace key" on the Machines page; the old key stops working at once. Then,
on that machine:

```sh
printf '%s\n' YOUR_NEW_KEY | ~/.local/bin/fleetwork-client configure --url https://fleetwork.example.com --key -

# Claude Code
claude mcp remove --scope user fleetwork
claude mcp add --scope user --transport http fleetwork https://fleetwork.example.com/mcp \
    --header "Authorization: Bearer YOUR_NEW_KEY"

# Codex: remove the old entry, then add the block from above with the new key
codex mcp remove fleetwork
```

## Removal

```sh
# Claude Code
claude plugin uninstall fleetwork@fleetwork
claude plugin marketplace remove fleetwork
claude mcp remove --scope user fleetwork

# Codex
codex plugin remove fleetwork@fleetwork
codex plugin marketplace remove fleetwork
codex mcp remove fleetwork

# The client, its configuration and state
rm ~/.local/bin/fleetwork-client
rm -r ~/.config/fleetwork
rm -rf ~/.local/state/fleetwork
```

Delete `~/.local/share/fleetwork-plugin` too if you installed from a release.
Then, on the Machines page, revoke the machine's key, or delete the machine to
remove its history too.

## Troubleshooting

Start on the machine that isn't showing up:

```sh
~/.local/bin/fleetwork-client doctor
```

It checks the configuration, the connection, the key, the versions, the plugin,
the hooks and the MCP server of both harnesses, and never prints the key. It also
says whether automatic updates are on and why the last one failed. Lines marked
`FAIL` say what to do. Lines marked `warn` point at the failed update or at a
risk: a file with the key that others can read, or a server named `fleetwork`
that a repository seems to bring along (`.mcp.json` or `.codex/config.toml`,
looked for from the directory you run it in up to the repository's root).

Don't use a `fleetwork` server that a repository brings along. In Claude Code the
hooks leave one from `.mcp.json` or an agent file alone, so Claude asks you
before using it. Codex doesn't tell the hooks where a server comes from.

A missing client or a dead server never blocks an agent: the hooks stay silent.
So a machine that shows nothing is the usual sign of a problem.

| Symptom | Check |
|---|---|
| No card for a session | Run `doctor`. In Codex, approve the hooks in `/hooks`. Restart the session after installing. |
| Cards appear, but never a plan | The MCP server must be named `fleetwork` and have the current key. Agents are asked to skip plans for questions and trivial edits. |
| Codex asks before every plan update | Add `default_tools_approval_mode = "approve"` to `[mcp_servers.fleetwork]`. |
| A client stays older than the server | Run `fleetwork-client update` there; it names the reason. |
| Updates lag after the server was down | After a failure the client holds back routine tool events for 60 seconds. |
| Sign-in or changes are refused with "the origin is not allowed" | Open the interface at exactly `FW_PUBLIC_URL`. |
| The container doesn't start | `docker compose logs fleetwork` names the variable at fault. |

## What is sent

For each hook event the client sends: the event name and time, the client version,
the harness, the session ID, a sub-agent's ID and type, the working directory (the
full path), the project name and Git branch, the model, the permission mode, how a
session started, the tool **name** and call ID, the notification type, whether a
stop was already blocked, the number of background tasks, the ID of the prompt,
the name of a slash command (not its arguments), whether a prompt is a background
agent's report, the IDs of running background agents, and the ID of an agent an
`Agent` call started with whether it runs in the background.

The plan tools send what the agent writes into them: the goal, the item texts,
notes and the reason for a revision.

The client never sends your prompts, tool input or output, or the agent's
messages.

To update itself, the client downloads two files from `git.skobk.in`. That host
sees the machine's address and the version asked for, but not your server's
address or the key. With automatic updates off, this happens only when you run
`fleetwork-client update`.

In the other direction the server can add short texts to the agent's context: an
instruction to keep a plan, one reminder, a note with your next prompt after a
finished plan, and the current plan after a resume or compaction. It can also block a stop once per turn while items are still in
progress.

## Token cost

Measured with version 0.1.0 as the difference in input tokens between two
sessions that got the same one-line prompt, one with Fleetwork and one without:

| Harness | Added to the context |
|---|---|
| Claude Code 2.1.358, Sonnet 5.6 | about 680 tokens |
| Codex CLI 0.173.0 | about 70 tokens, without the plugin's skill |

This is one measurement each, so take it as an order of magnitude. It is added
once per session and is then part of the cached context. On top of it, each
`plan_set` or `plan_update` costs what the agent writes in the call and a reply of
one line. Hooks that only report activity add nothing.

## Known limits

- Approving a permission request isn't reported by the harnesses, so a card shows
  waiting until that call finishes.
- With several parallel calls of the same tool, a question can stay open until the
  other call ends.
- A long tool call and a killed machine look the same to the server. It waits 2
  hours, then marks the card as quiet and unconfirmed.
- Codex doesn't report background tasks when a turn ends, so its session is shown
  as idle while they run.
- Codex doesn't report its Plan mode, and its agent declines the plan tools
  there by itself.
- Sub-agents are shown as activity only; they have no plans of their own.
- A machine can have at most 200 open sessions, and a plan at most 100 items.
- A machine gets 1,000 new sessions and 20 MB of plan data a day, refilled over
  the day. Beyond that, new sessions don't appear and plan calls are refused,
  while existing sessions keep reporting. A server restart resets both.
- There is one user and one password.
- Sessions that share a machine key aren't protected from each other. An agent
  that can read the key can write into another session on the same machine, and
  that text can reach the other agent's context.
- Releases aren't signed. The checksums come from the same host as the files, so
  they catch a damaged download, not a tampered release. This matters more with
  automatic updates: whoever controls that host or this repository can run code
  on your machines. Turn them off if that is too much trust.
- A client in a directory on a network file system such as NFS may be unable to
  update itself, because it can't lock the directory. Update it by hand.

## Licence

[MIT](LICENSE)
