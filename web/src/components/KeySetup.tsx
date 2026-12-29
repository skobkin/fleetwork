import type { ComponentChildren } from 'preact'
import { useEffect, useRef } from 'preact/hooks'

import type { MachineKey, Me } from '../api/types'
import {
  checksumCommand,
  claudeMcp,
  claudePlugin,
  claudeReplace,
  codexPlugin,
  codexProtect,
  codexRemove,
  codexToml,
  configureCommand,
  installCommands,
  releasesURL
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
        Download the client from the{' '}
        <a href={releasesURL} target="_blank" rel="noreferrer">
          releases page
        </a>
        {me.version === 'dev' ? ',' : `: version ${me.version} or newer. Take`}
        {me.version === 'dev' ? ' taking' : ''} the archive for its system,{' '}
        <code>{'fleetwork-client_<version>_<os>_<arch>.tar.gz'}</code>, into an empty folder. <code>{'<os>'}</code> is{' '}
        <code>linux</code> or <code>darwin</code> (macOS) and <code>{'<arch>'}</code> is <code>amd64</code> or{' '}
        <code>arm64</code>. Then run the commands below in that folder.
      </p>
      <details>
        <summary>Check the download first (optional)</summary>
        <p>
          Download <code>checksums.txt</code> into the same folder. Nothing stops the installation if this check fails,
          so run it first and stop if it reports a mismatch.
        </p>
        <CopyBlock label="Check on Linux" text={checksumCommand.linux} />
        <CopyBlock label="Check on macOS" text={checksumCommand.macos} />
      </details>
      <CopyBlock label="Install the client" text={installCommands} />
      <CopyBlock label="Give the client its key" text={configureCommand(me.public_url, key)} />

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
