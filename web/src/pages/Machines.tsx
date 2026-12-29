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
  // Since when the question is on screen, by the clock of event.timeStamp. A
  // tap counts from when it was made: it may be handled much later.
  const askedAt = useRef(Infinity)
  useEffect(() => {
    askedAt.current = performance.now()
    keep.current?.focus()
  }, [asking])
  const ask = (question: keyof typeof questions): void => {
    askedAt.current = Infinity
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
            onClick={(e) => e.timeStamp - askedAt.current >= readFor && answer(actions[asking])}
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
  /** The machine asked to be deleted, and its place in the list. */
  const leaving = useRef<{ id: number; at: number } | null>(null)
  // Lists are numbered as they are asked for, to tell an old answer from a new
  // one: the number of the latest request, of the latest answer shown (or that
  // must not be shown any more), and of the request that was the latest when
  // the shown key arrived.
  const lists = useRef({ asked: 0, shown: 0, key: 0 })
  // Set at once: a second click can come before the buttons are disabled.
  const running = useRef(false)

  const fail = (e: unknown): void => setError(e instanceof Error ? e.message : 'That did not work.')
  // Fetches the list and shows it, and forgets the key of a machine that is not
  // on it, unless the key may be of a machine newer than the list.
  const fetchList = useCallback(async (): Promise<void> => {
    const number = ++lists.current.asked
    let found: Machine[]
    try {
      found = (await api.machines()).machines
    } catch (e) {
      // Not worth a word if a newer list is shown already.
      if (number <= lists.current.shown) {
        return
      }
      throw e
    }
    if (number <= lists.current.shown) {
      return
    }
    lists.current.shown = number
    setMachines(found)
    setLoadError('')
    setCreated((c) => (c && number > lists.current.key && !found.some((m) => m.id === c.machine.id) ? null : c))
  }, [])
  const load = useCallback(async (): Promise<void> => {
    try {
      await fetchList()
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : 'Loading failed.')
    }
  }, [fetchList])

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
      // Without an answer, the change may still have been made; with a 404, the
      // machine was deleted elsewhere. Not awaited, and quiet, so that the
      // message above stays and the buttons come back.
      if (e instanceof ApiError && (e.status === 0 || e.status === 404)) {
        fetchList().catch(() => {})
      }
    }
    running.current = false
    setBusy(false)

    return done
  }

  const show = async (request: Promise<MachineKey>, replaced: boolean): Promise<void> => {
    const made = await request
    lists.current.key = lists.current.asked
    setCreated({ ...made, replaced })
  }

  const remove = (id: number, at: number): void =>
    void run(async () => {
      leaving.current = { id, at }
      await api.deleteMachine(id)
      // Also if the list cannot be loaded now, and whatever an older request
      // still says.
      lists.current.shown = lists.current.asked
      setMachines((old) => old?.filter((m) => m.id !== id) ?? null)
      setCreated((c) => (c?.machine.id === id ? null : c))
    })

  // A deleted row takes the focus with it: the row now in its place gets it, or
  // else the title. The row may go by the answer to the deletion, or by a list
  // that was loaded because of it.
  useEffect(() => {
    const gone = leaving.current
    if (!gone || !machines || machines.some((m) => m.id === gone.id)) {
      return
    }
    leaving.current = null
    if (document.activeElement === document.body) {
      const rows = list.current?.querySelectorAll<HTMLElement>(':scope > li')
      const next = rows?.[Math.min(gone.at, rows.length - 1)]
      ;(next ?? title.current)?.focus()
    }
  }, [machines])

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
              onDelete={() => remove(m.id, at)}
            />
          ))}
        </ul>
      )}
    </>
  )
}
