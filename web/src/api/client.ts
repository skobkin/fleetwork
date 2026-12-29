import type { Detail, MachineKey, Me, SessionList, Machine } from './types'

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

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api/v1${path}`, {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body)
    })
  } catch {
    throw new ApiError(0, 'Cannot reach the server.')
  }
  if (!res.ok) {
    if (res.status === 401) {
      unauthorized()
    }
    const problem = (await res.json().catch(() => null)) as { detail?: string } | null
    const retry = Number(res.headers.get('Retry-After'))
    throw new ApiError(res.status, problem?.detail || `The server answered ${res.status}.`, retry > 0 ? retry : null)
  }

  return (res.status === 204 ? undefined : await res.json()) as T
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
  createMachine: (name: string) => request<MachineKey>('POST', '/machines', { name }),
  replaceKey: (id: number) => request<MachineKey>('POST', `/machines/${id}/key`),
  revokeKey: (id: number) => request<void>('DELETE', `/machines/${id}/key`)
}
