import type { MachineKey, Me } from '../api/types'
import { claudeMcp, claudePlugin, clientCommands, codexPlugin, codexToml, releaseURL } from '../lib/setup'
import { CopyBlock } from './CopyBlock'

/** The one view of a new key, with what to run on the machine. */
export function KeySetup({ created, me, onDone }: { created: MachineKey; me: Me; onDone: () => void }) {
  const { key, machine } = created

  return (
    <section class="panel setup" aria-labelledby="setup-title">
      <h2 id="setup-title">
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
        for its system, then run:
      </p>
      <CopyBlock label="Client" text={clientCommands(me.public_url, key)} />

      <h3>Set up Claude Code</h3>
      <CopyBlock label="Claude Code: add the MCP server" text={claudeMcp(me.public_url, key)} />
      <CopyBlock label="Claude Code: install the plugin" text={claudePlugin} />

      <h3>Set up Codex</h3>
      <p>
        Add this to <code>~/.codex/config.toml</code>:
      </p>
      <CopyBlock label="Codex: config.toml" text={codexToml(me.public_url, key)} />
      <CopyBlock label="Codex: install the plugin" text={codexPlugin} />
      <p>
        Codex asks you to approve the hooks. Run <code>/hooks</code> in Codex and approve those of fleetwork.
      </p>

      <p>
        Check the setup with <code>fleetwork-client doctor</code>.
      </p>
      <button type="button" onClick={onDone}>
        I saved the key, hide it
      </button>
    </section>
  )
}
