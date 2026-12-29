import { describe, expect, it } from 'vitest'

import { claudeMcp, claudePlugin, clientCommands, codexPlugin, codexToml, releaseURL } from './setup'

const url = 'https://fw.domain.tld'

describe('setup blocks', () => {
  it('has the Claude command of the spec', () => {
    expect(claudeMcp(url, 'YOUR_TOKEN')).toBe(
      'claude mcp add --scope user --transport http fleetwork https://fw.domain.tld/mcp \\\n' +
        '    --header "Authorization: Bearer YOUR_TOKEN"'
    )
  })

  it('has the Codex block of the spec', () => {
    expect(codexToml(`${url}/`, 'YOUR_TOKEN')).toBe(
      [
        '[mcp_servers.fleetwork]',
        'url = "https://fw.domain.tld/mcp"',
        'http_headers = { "Authorization" = "Bearer YOUR_TOKEN" }',
        'default_tools_approval_mode = "approve"'
      ].join('\n')
    )
  })

  it('installs the plugin in both harnesses', () => {
    expect(claudePlugin).toBe(
      'claude plugin marketplace add https://git.skobk.in/skobkin/fleetwork.git\nclaude plugin install fleetwork@fleetwork'
    )
    expect(codexPlugin).toBe(
      'codex plugin marketplace add https://git.skobk.in/skobkin/fleetwork.git\ncodex plugin add fleetwork@fleetwork'
    )
  })

  it('links the release that matches the server', () => {
    expect(releaseURL('v1.2.0')).toBe('https://git.skobk.in/skobkin/fleetwork/releases/tag/v1.2.0')
    expect(releaseURL('dev')).toBe('https://git.skobk.in/skobkin/fleetwork/releases')
  })

  it('checks the download before configuring the client', () => {
    const text = clientCommands(url, 'fw_k')
    expect(text.indexOf('sha256sum --check')).toBeGreaterThan(-1)
    expect(text).toContain('fleetwork-client configure --url https://fw.domain.tld --key fw_k')
    expect(text.indexOf('sha256sum')).toBeLessThan(text.indexOf('configure'))
  })
})
