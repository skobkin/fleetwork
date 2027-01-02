import { useCallback, useEffect, useRef, useState } from 'preact/hooks'

import { api, ApiError } from '../api/client'
import type { APIToken, APITokenSecret } from '../api/types'
import { Confirm } from '../components/Confirm'
import { TokenSecret } from '../components/TokenSecret'
import { ago, stamp } from '../lib/time'
import { useNow } from '../lib/useNow'
import { useFleet } from '../stores/fleet'
import { useAuth } from '../stores/session'

// Nothing announces that a token was used, added or revoked.
const refreshEvery = 60_000

interface RowProps {
  token: APIToken
  now: number
  busy: boolean
  onRevoke: () => void
}

function AppRow({ token: t, now, busy, onRevoke }: RowProps) {
  const [asking, setAsking] = useState(false)
  const row = useRef<HTMLLIElement>(null)

  return (
    <li class="panel app" ref={row} tabIndex={-1}>
      <h3>
        <bdi>{t.name}</bdi>
      </h3>
      <p class="meta">
        <span>
          Token <code>fwa_{t.prefix}</code>
        </span>
        <span title={t.last_used_at ? stamp(t.last_used_at) : undefined}>
          {t.last_used_at ? `Last used ${ago(t.last_used_at, now)}` : 'Never used'}
        </span>
      </p>
      {asking ? (
        <Confirm
          text="The app loses access at once."
          yes="Yes, revoke"
          no="Keep the token"
          busy={busy}
          row={row}
          onClose={() => setAsking(false)}
          onYes={onRevoke}
        />
      ) : (
        <p class="actions">
          <button type="button" class="danger" disabled={busy} onClick={() => setAsking(true)}>
            Revoke
          </button>
        </p>
      )}
    </li>
  )
}

export function Apps() {
  const me = useAuth((s) => s.me)
  const snapshots = useFleet((s) => s.snapshots)
  const now = useNow()
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  // Apart from the error of an action, which the next loading must not clear.
  const [loadError, setLoadError] = useState('')
  // The secret lives only here, so it is gone once the page is left.
  const [created, setCreated] = useState<APITokenSecret | null>(null)
  const [busy, setBusy] = useState(false)
  const title = useRef<HTMLHeadingElement>(null)
  const list = useRef<HTMLUListElement>(null)
  /** The token asked to be revoked, and its place in the list. */
  const leaving = useRef<{ id: number; at: number } | null>(null)
  // Lists are numbered as they are asked for, to tell an old answer from a new
  // one: the number of the latest request, of the latest answer shown (or that
  // must not be shown any more), and of the request that was the latest when
  // the shown secret arrived.
  const lists = useRef({ asked: 0, shown: 0, secret: 0 })
  // Set at once: a second click can come before the buttons are disabled.
  const running = useRef(false)

  // Fetches the list and shows it, and forgets the secret of a token that is not
  // on it, unless the token may be newer than the list.
  const fetchList = useCallback(async (): Promise<void> => {
    const number = ++lists.current.asked
    let found: APIToken[]
    try {
      found = (await api.tokens()).tokens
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
    setTokens(found)
    setLoadError('')
    setCreated((c) => (c && number > lists.current.secret && !found.some((t) => t.id === c.token.id) ? null : c))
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
  }, [load, snapshots])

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
      setError(e instanceof Error ? e.message : 'That did not work.')
      // Without an answer, the change may still have been made; with a 404, the
      // token was revoked elsewhere. Not awaited, and quiet, so that the message
      // above stays and the buttons come back.
      if (e instanceof ApiError && (e.status === 0 || e.status === 404)) {
        fetchList().catch(() => {})
      }
    }
    running.current = false
    setBusy(false)

    return done
  }

  const revoke = (id: number, at: number): void =>
    void run(async () => {
      leaving.current = { id, at }
      await api.revokeToken(id)
      // Also if the list cannot be loaded now, and whatever an older request
      // still says.
      lists.current.shown = lists.current.asked
      setTokens((old) => old?.filter((t) => t.id !== id) ?? null)
      setCreated((c) => (c?.token.id === id ? null : c))
    })

  // A revoked row takes the focus with it: the row now in its place gets it, or
  // else the title. The row may go by the answer to the revocation, or by a list
  // that was loaded because of it.
  useEffect(() => {
    const gone = leaving.current
    if (!gone || !tokens || tokens.some((t) => t.id === gone.id)) {
      return
    }
    leaving.current = null
    if (document.activeElement === document.body) {
      const rows = list.current?.querySelectorAll<HTMLElement>(':scope > li')
      const next = rows?.[Math.min(gone.at, rows.length - 1)]
      ;(next ?? title.current)?.focus()
    }
  }, [tokens])

  const add = async (e: Event): Promise<void> => {
    e.preventDefault()
    const made = await run(async () => {
      const answer = await api.createToken(name.trim())
      lists.current.secret = lists.current.asked
      setCreated(answer)
    })
    if (made) {
      setName('')
    }
  }

  return (
    <>
      <h1 ref={title} tabIndex={-1}>
        Apps
      </h1>
      <p class="hint">Tokens let an app read sessions, and nothing else.</p>
      <form class="add" onSubmit={(e) => void add(e)}>
        <label>
          App name
          <input required maxLength={100} value={name} onInput={(e) => setName(e.currentTarget.value)} />
        </label>
        <button type="submit" class="primary" disabled={busy}>
          Add app
        </button>
      </form>
      {(error || loadError) && (
        <p class="error" role="alert">
          {error || loadError}
        </p>
      )}
      <p class="visually-hidden" role="status" data-testid="token-announcement">
        {created ? `New token for ${created.token.name} is shown below.` : ''}
      </p>
      {created && me && <TokenSecret key={created.secret} created={created} me={me} onDone={() => setCreated(null)} />}
      {tokens === null ? (
        <p class="empty">Loading.</p>
      ) : tokens.length === 0 ? (
        <p class="empty">No apps yet. Add one to get its token.</p>
      ) : (
        <ul class="plain" ref={list}>
          {tokens.map((t, at) => (
            <AppRow key={t.id} token={t} now={now} busy={busy} onRevoke={() => revoke(t.id, at)} />
          ))}
        </ul>
      )}
    </>
  )
}
