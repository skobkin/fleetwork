import type { ComponentChildren } from 'preact'
import { useEffect, useRef } from 'preact/hooks'

import type { MachineKey, Me } from '../api/types'
import {
  claudeMcp,
  claudePlugin,
  claudeReplace,
  clientCommands,
  codexPlugin,
  codexProtect,
  codexRemove,
  codexToml,
  releaseURL
} from '../lib/setup'
import { CopyBlock } from './CopyBlock'

/** Steps a machine that had a key has most likely taken already. */
function Plugin({ folded, children }: { folded: boolean; children: ComponentChildren }) {
  return folded ? (
    <details>
      <summary>If the plugin isn’t installed yet</summary>
      {children}
    </details>
  ) : (
    <>{children}</>
  )
}

/** A new key; replaced says that the machine had one before. */
export type CreatedKey = MachineKey & { replaced: boolean }

/** The one view of a new key, with what to run on the machine. */
export function KeySetup({ created, me, onDone }: { created: CreatedKey; me: Me; onDone: () => void }) {
  const { key, machine, replaced } = created
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => title.current?.focus(), [])

  return (
    <section class="panel setup" aria-labelledby="setup-title">
      <h2 id="setup-title" ref={title} tabIndex={-1}>
        Key for <bdi>{machine.name}</bdi>
      </h2>
      <p class="warning">
        Copy it now. It is not shown again once you leave this page. Commands you paste keep the key in your shell history.
      </p>
      <CopyBlock label="Key" text={key} />

      <h3>Install the client on the machine</h3>
      <p>
        <a href={releaseURL(me.version)} target="_blank" rel="noreferrer">
          Download the client and checksums.txt
        </a>{' '}
        for its system into an empty folder, then run the commands for that system there. If the checksum does not
        match, nothing is installed.
      </p>
      <CopyBlock label="Client on Linux" text={clientCommands(me.public_url, key, 'linux')} />
      <CopyBlock label="Client on macOS" text={clientCommands(me.public_url, key, 'macos')} />

      <h3>Set up Claude Code</h3>
      {replaced ? (
        <CopyBlock label="Claude Code: replace the MCP server" text={claudeReplace(me.public_url, key)} />
      ) : (
        <CopyBlock label="Claude Code: add the MCP server" text={claudeMcp(me.public_url, key)} />
      )}
      <Plugin folded={replaced}>
        <CopyBlock label="Claude Code: install the plugin" text={claudePlugin} />
      </Plugin>

      <h3>Set up Codex</h3>
      {replaced && <CopyBlock label="Codex: remove the old MCP server" text={codexRemove} />}
      <p>
        {replaced ? 'Then add' : 'Add'} this to <code>~/.codex/config.toml</code>:
      </p>
      <CopyBlock label="Codex: config.toml" text={codexToml(me.public_url, key)} />
      <p>Then keep the file to yourself:</p>
      <CopyBlock label="Codex: make config.toml private" text={codexProtect} />
      <Plugin folded={replaced}>
        <CopyBlock label="Codex: install the plugin" text={codexPlugin} />
        <p>
          Codex asks you to approve the hooks. Run <code>/hooks</code> in Codex and approve those of fleetwork.
        </p>
      </Plugin>

      <p>
        Check the setup with <code>~/.local/bin/fleetwork-client doctor</code>.
      </p>
      <button type="button" onClick={onDone}>
        I saved the key, hide it
      </button>
    </section>
  )
}
