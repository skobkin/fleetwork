import { useCallback, useEffect, useRef, useState } from 'preact/hooks'

import { api } from '../api/client'
import type { Summary } from '../api/types'
import { SessionRow } from '../components/SessionRow'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

// A first load this old is repeated when the live connection comes up.
const staleAfter = 5000

export function History() {
  const days = useAuth((s) => s.me?.retention_days)
  const now = useNow()
  const snapshots = useFleet((s) => s.snapshots)
  const [sessions, setSessions] = useState<Summary[]>([])
  const [next, setNext] = useState<number | null>(null)
  // Only a load that was asked for says that it is loading: one the page starts
  // by itself must not make it jump.
  const [busy, setBusy] = useState<'asked' | 'quiet' | null>('asked')
  const [error, setError] = useState('')

  // What is shown, for the functions that outlive a rendering.
  const list = useRef({
    sessions: [] as Summary[],
    pages: 0,
    busy: false,
    stale: false,
    last: null as number | null,
    next: null as number | null,
    /** When the latest load succeeded, or null if it failed. */
    loadedAt: null as number | null,
    /** The running load was asked for. */
    asked: false,
    /** The older page was asked for while the page was loading by itself. */
    wanted: false
  })

  // Loads the page before a cursor, or with null everything shown once more.
  const load = useCallback(async (before: number | null, asked: boolean): Promise<void> => {
    const shown = list.current
    if (shown.busy) {
      shown.stale = true

      return
    }
    shown.busy = true
    shown.last = before
    shown.asked = asked
    setBusy(asked || shown.wanted ? 'asked' : 'quiet')
    // A failure stays said until a load succeeds or the user tries again.
    if (asked) {
      setError('')
    }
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
      shown.next = cursor
      shown.loadedAt = performance.now()
      setSessions(found)
      setNext(cursor)
      setError('')
    } catch (e) {
      shown.loadedAt = null
      // The message is the answer to what was asked for meanwhile.
      shown.wanted = false
      setError(e instanceof Error ? e.message : 'Loading failed.')
    }
    shown.busy = false
    if (shown.stale) {
      shown.stale = false
      void load(null, false)
    } else if (shown.wanted && shown.next !== null) {
      shown.wanted = false
      void load(shown.next, true)
    } else {
      shown.wanted = false
      setBusy(null)
    }
  }, [])

  const older = (): void => {
    const shown = list.current
    if (!shown.busy) {
      void load(next, true)
    } else if (!shown.asked) {
      shown.wanted = true
      setBusy('asked')
    }
  }

  useEffect(() => void load(null, true), [load])
  // Also after a reconnect: many deletions at once close the connection rather
  // than being announced one by one. The first connection has missed nothing
  // that a load made just before it, or still under way, would not show.
  const connected = useRef(snapshots)
  useEffect(() => {
    const before = connected.current
    connected.current = snapshots
    const shown = list.current
    const old = !shown.busy && (shown.loadedAt === null || performance.now() - shown.loadedAt > staleAfter)
    if (before !== snapshots && (before > 0 || old)) {
      void load(null, false)
    }
  }, [load, snapshots])

  // A removal says that a session left the live ones: ended or deleted. For a
  // listed one, or one that may be in the answer under way, ask again.
  useEffect(
    () =>
      useFleet.subscribe((state, before) => {
        const gone = state.removal
        if (gone && gone !== before.removal) {
          const shown = list.current
          if (shown.busy || shown.sessions.some((s) => s.id === gone.id)) {
            void load(null, false)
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
          <button type="button" class="link" onClick={() => void load(list.current.last, true)}>
            Try again
          </button>
        </p>
      )}
      {busy === 'asked' && <p class="empty">Loading.</p>}
      {busy !== 'asked' && !error && sessions.length === 0 && <p class="empty">No session has ended yet.</p>}
      {next !== null && (
        // Stays in place, with the focus it may have, while anything loads. It
        // can still be pressed while the page loads by itself.
        <button type="button" aria-disabled={busy === 'asked'} onClick={older}>
          Show older sessions
        </button>
      )}
    </>
  )
}
