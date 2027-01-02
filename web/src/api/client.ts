import type { APIToken, APITokenSecret, Detail, MachineKey, Me, SessionList, Machine } from './types'

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly retryAfter: number | null = null
  ) {
    super(message)
  }
}

let unauthorized = (): void => {}

/** Sets what happens when the server no longer accepts the session. */
export function onUnauthorized(fn: () => void): void {
  unauthorized = fn
}

// A network path can die without the request ever failing.
const answerWithin = 20_000

const timedOut = 'The server did not answer in time.'
const unreachable = 'Cannot reach the server.'
// For requests that hand out a secret, which the server may have done already.
const keyMayExist = ' The key may still have been created: check the list, and replace the key if you did not see it.'
const tokenMayExist = ' The token may still have been created: check the list, and revoke it if you did not see it.'

async function request<T>(method: string, path: string, body?: unknown, ifUnanswered = ''): Promise<T> {
  const abort = new AbortController()
  // Runs until the body has been read, not only until the headers.
  const timer = setTimeout(() => abort.abort(), answerWithin)
  try {
    const res = await fetch(`/api/v1${path}`, {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: abort.signal
    })
    if (!res.ok) {
      if (res.status === 401) {
        unauthorized()
      }
      const problem = (await res.json().catch(() => null)) as { detail?: string } | null
      const retry = Number(res.headers.get('Retry-After'))
      throw new ApiError(res.status, problem?.detail || `The server answered ${res.status}.`, retry > 0 ? retry : null)
    }

    return (res.status === 204 ? undefined : await res.json()) as T
  } catch (e) {
    if (e instanceof ApiError) {
      throw e
    }
    throw new ApiError(0, (abort.signal.aborted ? timedOut : unreachable) + ifUnanswered)
  } finally {
    clearTimeout(timer)
  }
}

export const api = {
  login: (password: string) => request<void>('POST', '/login', { password }),
  logout: () => request<void>('POST', '/logout'),
  me: () => request<Me>('GET', '/me'),
  // The cursor is opaque: it goes back as it came.
  history: (before: number | null) =>
    request<SessionList>('GET', `/sessions?scope=history${before === null ? '' : `&before=${before}`}`),
  session: (id: number) => request<Detail>('GET', `/sessions/${id}`),
  machines: () => request<{ machines: Machine[] }>('GET', '/machines'),
  createMachine: (name: string) => request<MachineKey>('POST', '/machines', { name }, keyMayExist),
  replaceKey: (id: number) => request<MachineKey>('POST', `/machines/${id}/key`, undefined, keyMayExist),
  revokeKey: (id: number) => request<void>('DELETE', `/machines/${id}/key`),
  deleteMachine: (id: number) => request<void>('DELETE', `/machines/${id}`),
  tokens: () => request<{ tokens: APIToken[] }>('GET', '/tokens'),
  createToken: (name: string) => request<APITokenSecret>('POST', '/tokens', { name }, tokenMayExist),
  revokeToken: (id: number) => request<void>('DELETE', `/tokens/${id}`)
}
