import { useCallback, useEffect, useState } from 'preact/hooks'

import { api } from '../api/client'
import type { Summary } from '../api/types'
import { SessionRow } from '../components/SessionRow'
import { useNow } from '../lib/useNow'
import { useAuth } from '../stores/session'

export function History() {
  const days = useAuth((s) => s.me?.retention_days)
  const now = useNow()
  const [sessions, setSessions] = useState<Summary[]>([])
  const [next, setNext] = useState<number | null>(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')

  const load = useCallback(async (before: number | null): Promise<void> => {
    setBusy(true)
    setError('')
    try {
      const page = await api.history(before)
      setSessions((old) => (before === null ? page.sessions : [...old, ...page.sessions]))
      setNext(page.next_before)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Loading failed.')
    }
    setBusy(false)
  }, [])

  useEffect(() => void load(null), [load])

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
          <button type="button" class="link" onClick={() => void load(next)}>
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
