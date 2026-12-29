import { describe, expect, it } from 'vitest'

import { claudeMcp, claudePlugin, claudeReplace, clientCommands, codexPlugin, codexProtect, codexRemove, codexToml, releaseURL } from './setup'

const url = 'https://fw.domain.tld'

describe('setup blocks', () => {
  it('has the Claude command of the spec', () => {
    expect(claudeMcp(url, 'YOUR_TOKEN')).toBe(
      'claude mcp add --scope user --transport http fleetwork https://fw.domain.tld/mcp \\\n' +
        '    --header "Authorization: Bearer YOUR_TOKEN"'
    )
  })

  it('quotes an IPv6 address, which zsh would take for a pattern', () => {
    expect(clientCommands('http://[::1]:8080', 'fw_k', 'macos')).toContain(" --url 'http://[::1]:8080' --key -")
    expect(claudeMcp('http://[::1]:8080', 'fw_k')).toContain(" fleetwork 'http://[::1]:8080/mcp' ")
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

  it('keeps the key out of the arguments of a program', () => {
    const commands = clientCommands(url, 'fw_secret', 'linux')
    const withKey = commands.split('\n').filter(line => line.includes('fw_secret'))

    // printf is built into the shell, so the key is in no process list.
    expect(withKey).toEqual([expect.stringMatching(/^printf '%s\\n' fw_secret \| /)])
    expect(commands).toContain('--key -')
  })

  it('makes the Codex configuration private', () => {
    expect(codexProtect).toBe('chmod 600 ~/.codex/config.toml')
  })

  it('links the release that matches the server', () => {
    expect(releaseURL('v1.2.0')).toBe('https://git.skobk.in/skobkin/fleetwork/releases/tag/v1.2.0')
    expect(releaseURL('dev')).toBe('https://git.skobk.in/skobkin/fleetwork/releases')
  })

  it('removes the server first when a key is replaced', () => {
    expect(claudeReplace(url, 'fw_new')).toBe(`claude mcp remove --scope user fleetwork\n${claudeMcp(url, 'fw_new')}`)
    expect(codexRemove).toBe('codex mcp remove fleetwork')
  })

  it('installs nothing when the checksum does not match', () => {
    const tail = [
      'mkdir -p ~/.local/bin &&',
      'tar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client &&',
      "printf '%s\\n' fw_k | ~/.local/bin/fleetwork-client configure --url https://fw.domain.tld --key -"
    ]
    expect(clientCommands(url, 'fw_k', 'linux')).toBe(['sha256sum --check --ignore-missing checksums.txt &&', ...tail].join('\n'))
    expect(clientCommands(url, 'fw_k', 'macos')).toBe(['shasum -a 256 --check --ignore-missing checksums.txt &&', ...tail].join('\n'))
  })
})
