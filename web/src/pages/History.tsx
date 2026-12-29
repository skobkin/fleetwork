import { useCallback, useEffect, useRef, useState } from 'preact/hooks'

import { api } from '../api/client'
import type { Summary } from '../api/types'
import { SessionRow } from '../components/SessionRow'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

export function History() {
  const days = useAuth((s) => s.me?.retention_days)
  const now = useNow()
  const snapshots = useFleet((s) => s.snapshots)
  const [sessions, setSessions] = useState<Summary[]>([])
  const [next, setNext] = useState<number | null>(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')

  // What is shown, for the functions that outlive a rendering.
  const list = useRef({
    sessions: [] as Summary[],
    pages: 0,
    busy: false,
    stale: false,
    last: null as number | null
  })

  // Loads the page before a cursor, or with null everything shown once more.
  const load = useCallback(async (before: number | null): Promise<void> => {
    const shown = list.current
    if (shown.busy) {
      shown.stale = true

      return
    }
    shown.busy = true
    shown.last = before
    setBusy(true)
    setError('')
    try {
      const older = before !== null
      const found = older ? [...shown.sessions] : []
      let cursor = before
      let pages = older ? shown.pages : 0
      do {
        const page = await api.history(cursor)
        found.push(...page.sessions)
        cursor = page.next_before
        pages++
      } while (!older && pages < shown.pages && cursor !== null)
      shown.sessions = found
      shown.pages = pages
      setSessions(found)
      setNext(cursor)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Loading failed.')
    }
    shown.busy = false
    if (shown.stale) {
      shown.stale = false
      void load(null)
    } else {
      setBusy(false)
    }
  }, [])

  // Also after a reconnect: many deletions at once close the connection rather
  // than being announced one by one.
  useEffect(() => void load(null), [load, snapshots])

  // A removal says that a session left the live ones: ended or deleted. For a
  // listed one, or one that may be in the answer under way, ask again.
  useEffect(
    () =>
      useFleet.subscribe((state, before) => {
        const gone = state.removal
        if (gone && gone !== before.removal) {
          const shown = list.current
          if (shown.busy || shown.sessions.some((s) => s.id === gone.id)) {
            void load(null)
          }
        }
      }),
    [load]
  )

  return (
    <>
      <h1>History</h1>
      {days !== undefined && <p class="hint">Ended sessions are deleted after {days} days.</p>}
      {sessions.map((s) => (
        <SessionRow key={s.id} session={s} now={now} />
      ))}
      {error && (
        <p class="error" role="alert">
          {error}{' '}
          <button type="button" class="link" onClick={() => void load(list.current.last)}>
            Try again
          </button>
        </p>
      )}
      {busy && <p class="empty">Loading.</p>}
      {!busy && !error && sessions.length === 0 && <p class="empty">No session has ended yet.</p>}
      {!busy && next !== null && (
        <button type="button" onClick={() => void load(next)}>
          Show older sessions
        </button>
      )}
    </>
  )
}
