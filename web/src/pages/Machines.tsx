import { useCallback, useEffect, useState } from 'preact/hooks'

import { api } from '../api/client'
import type { Machine, MachineKey } from '../api/types'
import { KeySetup } from '../components/KeySetup'
import { ago, stamp } from '../lib/time'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

interface RowProps {
  machine: Machine
  now: number
  onReplace: () => void
  onRevoke: () => void
}

function MachineRow({ machine: m, now, onReplace, onRevoke }: RowProps) {
  const [asking, setAsking] = useState<'replace' | 'revoke' | null>(null)
  const revoked = m.key_prefix === null

  return (
    <li class="panel machine">
      <h3>
        <bdi>{m.name}</bdi>
      </h3>
      <p class="meta">
        {revoked ? (
          <span class="badge">Key revoked</span>
        ) : (
          <span>
            Key <code>fw_{m.key_prefix}</code>
          </span>
        )}
        <span title={m.last_used_at ? stamp(m.last_used_at) : undefined}>
          {m.last_used_at ? `Last used ${ago(m.last_used_at, now)}` : 'Never used'}
        </span>
        {m.client_version && (
          <span>
            Client <bdi>{m.client_version}</bdi>
          </span>
        )}
        {m.client_outdated && <span class="badge">Older than the server, update the client</span>}
        <span>
          {m.open_sessions} open {m.open_sessions === 1 ? 'session' : 'sessions'}
        </span>
      </p>
      {asking === null ? (
        <p class="actions">
          <button type="button" onClick={() => (revoked ? onReplace() : setAsking('replace'))}>
            {revoked ? 'Create new key' : 'Replace key'}
          </button>
          {!revoked && (
            <button type="button" class="danger" onClick={() => setAsking('revoke')}>
              Revoke key
            </button>
          )}
        </p>
      ) : (
        <div class="actions">
          <p>
            {asking === 'replace'
              ? 'The old key stops working at once. Sessions and history stay.'
              : 'The key stops working at once and the open sessions end.'}
          </p>
          <button
            type="button"
            class="danger"
            onClick={() => {
              const confirmed = asking === 'replace' ? onReplace : onRevoke
              setAsking(null)
              confirmed()
            }}
          >
            {asking === 'replace' ? 'Yes, replace' : 'Yes, revoke'}
          </button>
          <button type="button" onClick={() => setAsking(null)}>
            Keep the key
          </button>
        </div>
      )}
    </li>
  )
}

export function Machines() {
  const me = useAuth((s) => s.me)
  const version = useFleet((s) => s.machinesVersion)
  const now = useNow()
  const [machines, setMachines] = useState<Machine[] | null>(null)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  // The key lives only here, so it is gone once the page is left.
  const [created, setCreated] = useState<MachineKey | null>(null)

  const fail = (e: unknown): void => setError(e instanceof Error ? e.message : 'That did not work.')
  const load = useCallback(async (): Promise<void> => {
    try {
      setMachines((await api.machines()).machines)
    } catch (e) {
      fail(e)
    }
  }, [])

  useEffect(() => void load(), [load, version])

  const run = async (action: () => Promise<MachineKey | void>): Promise<boolean> => {
    setError('')
    try {
      const result = await action()
      if (result) {
        setCreated(result)
      }
      await load()

      return true
    } catch (e) {
      fail(e)

      return false
    }
  }

  const add = async (e: Event): Promise<void> => {
    e.preventDefault()
    if (await run(() => api.createMachine(name.trim()))) {
      setName('')
    }
  }

  return (
    <>
      <h1>Machines</h1>
      <form class="add" onSubmit={(e) => void add(e)}>
        <label>
          Machine name
          <input required maxLength={100} value={name} onInput={(e) => setName(e.currentTarget.value)} />
        </label>
        <button type="submit" class="primary">
          Add machine
        </button>
      </form>
      {error && (
        <p class="error" role="alert">
          {error}
        </p>
      )}
      {created && me && <KeySetup key={created.key} created={created} me={me} onDone={() => setCreated(null)} />}
      {machines === null ? (
        <p class="empty">Loading.</p>
      ) : machines.length === 0 ? (
        <p class="empty">No machines yet. Add one to get its key and setup commands.</p>
      ) : (
        <ul class="plain">
          {machines.map((m) => (
            <MachineRow
              key={m.id}
              machine={m}
              now={now}
              onReplace={() => void run(() => api.replaceKey(m.id))}
              onRevoke={() =>
                void run(async () => {
                  await api.revokeKey(m.id)
                  setCreated((c) => (c?.machine.id === m.id ? null : c))
                })
              }
            />
          ))}
        </ul>
      )}
    </>
  )
}
