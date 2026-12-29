import { useCallback, useEffect, useRef, useState } from 'preact/hooks'

import { api } from '../api/client'
import type { Machine, MachineKey } from '../api/types'
import { KeySetup, type CreatedKey } from '../components/KeySetup'
import { ago, stamp } from '../lib/time'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

interface RowProps {
  machine: Machine
  now: number
  busy: boolean
  onReplace: () => void
  onRevoke: () => void
}

function MachineRow({ machine: m, now, busy, onReplace, onRevoke }: RowProps) {
  const [asking, setAsking] = useState<'replace' | 'revoke' | null>(null)
  const revoked = m.key_prefix === null
  const confirm = useRef<HTMLButtonElement>(null)
  useEffect(() => confirm.current?.focus(), [asking])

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
          <button type="button" disabled={busy} onClick={() => (revoked ? onReplace() : setAsking('replace'))}>
            {revoked ? 'Create new key' : 'Replace key'}
          </button>
          {!revoked && (
            <button type="button" class="danger" disabled={busy} onClick={() => setAsking('revoke')}>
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
            ref={confirm}
            type="button"
            class="danger"
            disabled={busy}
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
  const [created, setCreated] = useState<CreatedKey | null>(null)
  const [busy, setBusy] = useState(false)
  // Set at once: a second click can come before the buttons are disabled.
  const running = useRef(false)

  const fail = (e: unknown): void => setError(e instanceof Error ? e.message : 'That did not work.')
  const load = useCallback(async (): Promise<void> => {
    try {
      setMachines((await api.machines()).machines)
    } catch (e) {
      fail(e)
    }
  }, [])

  useEffect(() => void load(), [load, version])

  const run = async (action: () => Promise<unknown>): Promise<boolean> => {
    if (running.current) {
      return false
    }
    running.current = true
    setBusy(true)
    setError('')
    let done = false
    try {
      await action()
      await load()
      done = true
    } catch (e) {
      fail(e)
    }
    running.current = false
    setBusy(false)

    return done
  }

  const show = async (request: Promise<MachineKey>, replaced: boolean): Promise<void> => {
    setCreated({ ...(await request), replaced })
  }

  const add = async (e: Event): Promise<void> => {
    e.preventDefault()
    if (await run(() => show(api.createMachine(name.trim()), false))) {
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
        <button type="submit" class="primary" disabled={busy}>
          Add machine
        </button>
      </form>
      {error && (
        <p class="error" role="alert">
          {error}
        </p>
      )}
      <p class="visually-hidden" role="status" data-testid="key-announcement">
        {created ? `New key for ${created.machine.name} is shown below.` : ''}
      </p>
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
              busy={busy}
              onReplace={() => void run(() => show(api.replaceKey(m.id), true))}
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
