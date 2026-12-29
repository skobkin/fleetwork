import { describe, expect, it } from 'vitest'

import { claudeMcp, claudePlugin, claudeReplace, checksumCommand, codexPlugin, codexProtect, codexRemove, codexToml, configureCommand, installCommands, releasesURL } from './setup'

const url = 'https://fw.domain.tld'

describe('setup blocks', () => {
  it('has the Claude command of the spec', () => {
    expect(claudeMcp(url, 'YOUR_TOKEN')).toBe(
      'claude mcp add --scope user --transport http fleetwork https://fw.domain.tld/mcp \\\n' +
        '    --header "Authorization: Bearer YOUR_TOKEN"'
    )
  })

  it('quotes an IPv6 address, which zsh would take for a pattern', () => {
    expect(configureCommand('http://[::1]:8080', 'fw_k')).toContain(" --url 'http://[::1]:8080' --key -")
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
    // printf is built into the shell, so the key is in no process list.
    expect(configureCommand(url, 'fw_secret')).toBe(
      "printf '%s\\n' fw_secret | ~/.local/bin/fleetwork-client configure --url https://fw.domain.tld --key -"
    )
  })

  it('makes the Codex configuration private', () => {
    expect(codexProtect).toBe('chmod 600 ~/.codex/config.toml')
  })

  it('links the releases page, never one release', () => {
    expect(releasesURL).toBe('https://git.skobk.in/skobkin/fleetwork/releases')
  })

  it('removes the server first when a key is replaced', () => {
    expect(claudeReplace(url, 'fw_new')).toBe(`claude mcp remove --scope user fleetwork\n${claudeMcp(url, 'fw_new')}`)
    expect(codexRemove).toBe('codex mcp remove fleetwork')
  })

  it('installs with one chain that needs no key', () => {
    expect(installCommands).toBe(
      'mkdir -p ~/.local/bin &&\ntar -xzf fleetwork-client_*.tar.gz -C ~/.local/bin fleetwork-client'
    )
  })

  it('has a checksum command for each system', () => {
    expect(checksumCommand.linux).toBe('sha256sum --check --ignore-missing checksums.txt')
    expect(checksumCommand.macos).toBe('shasum -a 256 --check --ignore-missing checksums.txt')
  })
})
