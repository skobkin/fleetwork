// The commands the key page shows. Keys are base64url and the URL is the
// server's own setting, so neither needs more quoting than given here.

const repository = 'https://git.skobk.in/skobkin/fleetwork'
const marketplace = `${repository}.git`

const base = (url: string): string => url.replace(/\/+$/, '')

export function releaseURL(version: string): string {
  return version === 'dev' ? `${repository}/releases` : `${repository}/releases/tag/${encodeURIComponent(version)}`
}

export function clientCommands(url: string, key: string): string {
  return [
    '# In the folder with the downloaded archive and checksums.txt',
    '# (on macOS: shasum -a 256 --check --ignore-missing checksums.txt)',
    'sha256sum --check --ignore-missing checksums.txt',
    'mkdir -p ~/.local/bin',
    'tar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client',
    `fleetwork-client configure --url ${base(url)} --key ${key}`
  ].join('\n')
}

export function claudeMcp(url: string, key: string): string {
  return `claude mcp add --scope user --transport http fleetwork ${base(url)}/mcp \\\n    --header "Authorization: Bearer ${key}"`
}

export const claudePlugin = `claude plugin marketplace add ${marketplace}\nclaude plugin install fleetwork@fleetwork`

export const codexPlugin = `codex plugin marketplace add ${marketplace}\ncodex plugin add fleetwork@fleetwork`

export function codexToml(url: string, key: string): string {
  return [
    '[mcp_servers.fleetwork]',
    `url = "${base(url)}/mcp"`,
    `http_headers = { "Authorization" = "Bearer ${key}" }`,
    'default_tools_approval_mode = "approve"'
  ].join('\n')
}
