import { useState } from 'preact/hooks'

import { ApiError } from '../api/client'
import { Logo } from '../components/Logo'
import { duration } from '../lib/time'
import { useAuth } from '../stores/session'

function explain(e: unknown): string {
  if (!(e instanceof ApiError)) {
    return 'Signing in failed.'
  }
  switch (e.status) {
    case 401:
      return 'Wrong password.'
    case 429:
      return e.retryAfter === null
        ? 'Too many attempts. Wait a few minutes.'
        : `Too many attempts. Try again in ${duration(Math.ceil(e.retryAfter / 60) * 60_000)}.`
    case 503:
      return 'The server is busy. Try again in a few seconds.'
    default:
      return e.message
  }
}

export function Login() {
  const signIn = useAuth((s) => s.signIn)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: Event): Promise<void> => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await signIn(password)
    } catch (err) {
      setError(explain(err))
      setBusy(false)
    }
  }

  return (
    <main class="login">
      <form class="panel" onSubmit={(e) => void submit(e)}>
        <h1>
          <Logo />
        </h1>
        <label>
          Password
          <input
            type="password"
            autocomplete="current-password"
            required
            autofocus
            value={password}
            onInput={(e) => setPassword(e.currentTarget.value)}
          />
        </label>
        {error && (
          <p class="error" role="alert">
            {error}
          </p>
        )}
        <button type="submit" class="primary" disabled={busy}>
          Sign in
        </button>
      </form>
    </main>
  )
}
