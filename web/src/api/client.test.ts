import { describe, expect, it, vi } from 'vitest'

import { api, ApiError } from './client'

const reply = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  vi.fn(async () => new Response(body === null ? null : JSON.stringify(body), { status, headers }))

describe('api', () => {
  it('passes the history cursor back unchanged', async () => {
    const fetch = reply(200, { sessions: [], next_before: null })
    vi.stubGlobal('fetch', fetch)
    await api.history(5)
    await api.history(null)
    expect(fetch.mock.calls.map((c) => (c as unknown[])[0])).toEqual([
      '/api/v1/sessions?scope=history&before=5',
      '/api/v1/sessions?scope=history'
    ])
  })

  it('reports the problem detail and how long to wait', async () => {
    vi.stubGlobal('fetch', reply(429, { detail: 'too many attempts' }, { 'Retry-After': '90' }))
    const err = await api.login('x').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 429, message: 'too many attempts', retryAfter: 90 })
  })

  it('accepts an empty reply', async () => {
    vi.stubGlobal('fetch', reply(204, null))
    await expect(api.revokeKey(2)).resolves.toBeUndefined()
  })

  it('says when the server cannot be reached', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('failed'))))
    await expect(api.me()).rejects.toMatchObject({ status: 0, message: 'Cannot reach the server.' })
  })
})
