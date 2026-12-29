import { useCallback, useEffect, useRef, useState } from 'preact/hooks'

import { api, ApiError } from '../api/client'
import type { Machine, MachineKey } from '../api/types'
import { KeySetup, type CreatedKey } from '../components/KeySetup'
import { ago, stamp } from '../lib/time'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

// A question takes no yes this soon: the button may have appeared under a
// finger or pointer that is still tapping twice.
const readFor = 500

// Nothing announces that a machine was used or that its sessions changed.
const refreshEvery = 60_000

interface RowProps {
  machine: Machine
  now: number
  busy: boolean
  onReplace: () => void
  onRevoke: () => void
  onDelete: () => void
}

/** What is asked before an action that can't be taken back. */
const questions = {
  replace: {
    text: 'The old key stops working at once. Sessions and history stay.',
    yes: 'Yes, replace',
    no: 'Keep the key'
  },
  revoke: { text: 'The key stops working at once and the open sessions end.', yes: 'Yes, revoke', no: 'Keep the key' },
  delete: {
    text: "This deletes the machine, its key and all its sessions, including the history. It can't be undone.",
    yes: 'Yes, delete',
    no: 'Keep the machine'
  }
}

function MachineRow({ machine: m, now, busy, onReplace, onRevoke, onDelete }: RowProps) {
  const [asking, setAsking] = useState<keyof typeof questions | null>(null)
  const actions = { replace: onReplace, revoke: onRevoke, delete: onDelete }
  const revoked = m.key_prefix === null
  const row = useRef<HTMLLIElement>(null)
  // The safe answer takes the focus, so that a held Enter confirms nothing.
  const keep = useRef<HTMLButtonElement>(null)
  useEffect(() => keep.current?.focus(), [asking])
  const askedAt = useRef(0)
  const ask = (question: keyof typeof questions): void => {
    askedAt.current = performance.now()
    setAsking(question)
  }

  // The buttons pressed are about to go or be disabled, so the row takes the
  // focus. A new key then takes it for its heading.
  const answer = (then?: () => void): void => {
    row.current?.focus()
    setAsking(null)
    then?.()
  }

  return (
    <li class="panel machine" ref={row} tabIndex={-1}>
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
          <button type="button" disabled={busy} onClick={() => (revoked ? answer(onReplace) : ask('replace'))}>
            {revoked ? 'Create new key' : 'Replace key'}
          </button>
          {!revoked && (
            <button type="button" class="danger" disabled={busy} onClick={() => ask('revoke')}>
              Revoke key
            </button>
          )}
          <button type="button" class="danger" disabled={busy} onClick={() => ask('delete')}>
            Delete machine
          </button>
        </p>
      ) : (
        <div class="actions">
          <p>{questions[asking].text}</p>
          <button ref={keep} type="button" onClick={() => answer()}>
            {questions[asking].no}
          </button>
          {/* Ignored for a moment rather than disabled, which would be read out and seen to flicker. */}
          <button
            type="button"
            class="danger"
            disabled={busy}
            onClick={() => performance.now() - askedAt.current >= readFor && answer(actions[asking])}
          >
            {questions[asking].yes}
          </button>
        </div>
      )}
    </li>
  )
}

export function Machines() {
  const me = useAuth((s) => s.me)
  const version = useFleet((s) => s.machinesVersion)
  // A change made while the connection was down is announced to nobody.
  const snapshots = useFleet((s) => s.snapshots)
  const now = useNow()
  const [machines, setMachines] = useState<Machine[] | null>(null)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  // Apart from the error of an action, which the next loading must not clear.
  const [loadError, setLoadError] = useState('')
  // The key lives only here, so it is gone once the page is left.
  const [created, setCreated] = useState<CreatedKey | null>(null)
  const [busy, setBusy] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  const list = useRef<HTMLUListElement>(null)
  /** Where the latest deleted machine was in the list. */
  const [deleted, setDeleted] = useState<{ at: number } | null>(null)
  // Set at once: a second click can come before the buttons are disabled.
  const running = useRef(false)

  const fail = (e: unknown): void => setError(e instanceof Error ? e.message : 'That did not work.')
  const load = useCallback(async (): Promise<void> => {
    try {
      setMachines((await api.machines()).machines)
      setLoadError('')
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : 'Loading failed.')
    }
  }, [])

  useEffect(() => {
    void load()
    const timer = setInterval(() => void load(), refreshEvery)

    return () => clearInterval(timer)
  }, [load, version, snapshots])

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
      // Without an answer, the change may still have been made. Not awaited,
      // and quiet, so that the message above stays and the buttons come back.
      if (e instanceof ApiError && e.status === 0) {
        api.machines().then(
          (list) => {
            setMachines(list.machines)
            setLoadError('')
          },
          () => {}
        )
      }
    }
    running.current = false
    setBusy(false)

    return done
  }

  const show = async (request: Promise<MachineKey>, replaced: boolean): Promise<void> => {
    setCreated({ ...(await request), replaced })
  }

  const remove = async (id: number, at: number): Promise<void> => {
    const done = await run(async () => {
      await api.deleteMachine(id)
      setCreated((c) => (c?.machine.id === id ? null : c))
      // Also if the list cannot be loaded now.
      setMachines((old) => old?.filter((m) => m.id !== id) ?? null)
    })
    if (done) {
      setDeleted({ at })
    }
  }

  // The deleted row has taken the focus with it: the row now in its place gets
  // it, or else the title.
  useEffect(() => {
    if (deleted && document.activeElement === document.body) {
      const rows = list.current?.querySelectorAll<HTMLElement>(':scope > li')
      const next = rows?.[Math.min(deleted.at, rows.length - 1)]
      ;(next ?? title.current)?.focus()
    }
  }, [deleted])

  const add = async (e: Event): Promise<void> => {
    e.preventDefault()
    if (await run(() => show(api.createMachine(name.trim()), false))) {
      setName('')
    }
  }

  return (
    <>
      <h1 ref={title} tabIndex={-1}>
        Machines
      </h1>
      <form class="add" onSubmit={(e) => void add(e)}>
        <label>
          Machine name
          <input required maxLength={100} value={name} onInput={(e) => setName(e.currentTarget.value)} />
        </label>
        <button type="submit" class="primary" disabled={busy}>
          Add machine
        </button>
      </form>
      {(error || loadError) && (
        <p class="error" role="alert">
          {error || loadError}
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
        <ul class="plain" ref={list}>
          {machines.map((m, at) => (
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
              onDelete={() => void remove(m.id, at)}
            />
          ))}
        </ul>
      )}
    </>
  )
}
