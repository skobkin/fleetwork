// The commands the key page shows. Keys are base64url and the URL is the
// server's own setting, so neither needs more quoting than given here.

const repository = 'https://git.skobk.in/skobkin/fleetwork'
const marketplace = `${repository}.git`

const base = (url: string): string => url.replace(/\/+$/, '')

// zsh takes the brackets of an IPv6 address for a file name pattern.
const argument = (url: string): string => (url.includes('[') ? `'${url}'` : url)

/** The list of all releases: the client need not be the server's own version. */
export const releasesURL = `${repository}/releases`

export type System = 'linux' | 'macos'

/** To run in the folder with the download, before installing. */
export const checksumCommand: Record<System, string> = {
  linux: 'sha256sum --check --ignore-missing checksums.txt',
  macos: 'shasum -a 256 --check --ignore-missing checksums.txt'
}

// No comments in any of these: an interactive zsh would run them.
export const installCommands = [
  'mkdir -p ~/.local/bin',
  'tar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client'
].join(' &&\n')

// The key reaches the client through printf, which is built into the shell: in
// an argument, other users of the machine could read it from the process list.
export const configureCommand = (url: string, key: string): string =>
  `printf '%s\\n' ${key} | ~/.local/bin/fleetwork-client configure --url ${argument(base(url))} --key -`

export function claudeMcp(url: string, key: string): string {
  return `claude mcp add --scope user --transport http fleetwork ${argument(`${base(url)}/mcp`)} \\\n    --header "Authorization: Bearer ${key}"`
}

/** Claude refuses to add a server that exists, so a new key replaces it. */
export const claudeReplace = (url: string, key: string): string =>
  `claude mcp remove --scope user fleetwork\n${claudeMcp(url, key)}`

/** A second table of the same name would break Codex's configuration. */
export const codexRemove = 'codex mcp remove fleetwork'

export const claudePlugin = `claude plugin marketplace add ${marketplace}\nclaude plugin install fleetwork@fleetwork`

export const codexPlugin = `codex plugin marketplace add ${marketplace}\ncodex plugin add fleetwork@fleetwork`

/** The block holds the key, and Codex may have created the file readable. */
export const codexProtect = 'chmod 600 ~/.codex/config.toml'

export function codexToml(url: string, key: string): string {
  return [
    '[mcp_servers.fleetwork]',
    `url = "${base(url)}/mcp"`,
    `http_headers = { "Authorization" = "Bearer ${key}" }`,
    'default_tools_approval_mode = "approve"'
  ].join('\n')
}
