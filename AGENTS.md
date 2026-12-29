# Fleetwork

Self-hosted dashboard for coding agents: a Go server with an embedded Preact UI,
a hook client and a plugin for Claude Code and Codex. User documentation is in
[README.md](README.md), the design in
[docs/superpowers/specs](docs/superpowers/specs).

## Layout

- `cmd/fleetwork` server commands, `cmd/fleetwork-client` hook client
- `internal/` server and client packages; `internal/config` holds every setting
- `web/` Preact UI; its build writes `internal/frontend/dist`, where only the
  placeholder `index.html` is committed
- `plugin/`, `.claude-plugin/marketplace.json` plugin for both harnesses
- `.woodpecker/`, `.goreleaser.yaml`, `Dockerfile`, `ci/` build and release

## Checks

Go:

```sh
golangci-lint fmt ./... && golangci-lint run ./... && go vet ./... && go test -race ./...
```

Frontend, in a `node:24-alpine` container, inside `web/`:

```sh
npm ci && npm run lint && npm run typecheck && npm run test && npm run build
```

## Rules

- Settings are `FW_` environment variables only. A new one goes into
  `internal/config` and the table in README.md.
- Secrets never appear in logs or errors.
- `fleetwork-client` uses only the standard library, `internal/hookproto` and, to
  update itself, `github.com/skobkin/go4updates`.
- No prompt text, tool input or output, or agent message leaves the client. Of a
  prompt only its ID, a slash command's name and whether it is a background
  report are sent; of agents, their IDs and types.
- Agent text is untrusted: render it as plain text and limit its length.
- The API contract is shared through `internal/contract/testdata`, which the Go,
  frontend and client tests read.
- The setup commands exist in `web/src/lib/setup.ts`, README.md and, for file
  names, `.goreleaser.yaml`. Change them together.
- Installed clients update themselves and rely on the release address, the names
  of the client archive, the file in it and `checksums.txt`, and on
  `fleetwork-client version` printing only the version. If one of these changes,
  they can't update any more.
- English comments, Conventional Commits.
- Update UPGRADE.md in the same PR as any breaking change: a required client or
  plugin update, a changed setting or API, a manual step, or a database an older
  server can't open. Agree the next version and its date with the user before
  adding a section; never choose them alone, and never write "unreleased", "not
  released yet" or the like. One section per version: if the next version already
  has one with the agreed version and date, merge further changes into its notes
  and steps instead of adding another notice; if the date moved, agree on the new
  one and change it there.

## Woodpecker settings

The repository owner sets these in Woodpecker:

- Require approval for pull requests from others before their pipelines run.
- Limit the secrets `GITEA_TOKEN`, `DOCKER_LOGIN`, `DOCKER_TOKEN`, `GHCR_LOGIN`,
  `GHCR_TOKEN`, `INSTANCE_BASE_URL` and `INSTANCE_TOKEN` to tag events. All must
  exist before a tag is pushed: a missing one stops the whole tag pipeline.
- Limit `INSTANCE_BASE_URL` (`https://host[:port]`, or `off` to disable
  announcements) and `INSTANCE_TOKEN` (scope `write:statuses`) to the image
  `skobkin/woodpecker-mastodon-post` too.
- Allow `woodpeckerci/plugin-docker-buildx:6` as a privileged plugin
  (`WOODPECKER_PLUGINS_PRIVILEGED`).

## Releasing

Tag a commit on `master` `<version>`, such as `0.1.0`, without a leading `v`, and
push the tag. No file needs a version change.

The tag publishes the client and plugin to a Forgejo release and the server image
to Docker Hub and GHCR. `ci/check-release-tag.sh` fails the pipeline if the tag
is not `X.Y.Z`.

`.woodpecker/announce.yaml` then posts the release and its notes to the Fediverse.
If that fails, post by hand: restarting the pipeline runs the release again.

The plugin manifests have no `version` on purpose: with one, Claude Code ignores
plugin changes until it is raised. Without it, Claude Code goes by the commit.
