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

  /** A server that sends nothing more, at the start or in the middle. */
  function hang(where: 'headers' | 'body', status = 200): void {
    vi.useFakeTimers()
    vi.stubGlobal(
      'fetch',
      vi.fn((_: string, init: RequestInit) => {
        const aborted = (fail: (e: unknown) => void): void =>
          init.signal!.addEventListener('abort', () => fail(new DOMException('aborted', 'AbortError')))
        if (where === 'headers') {
          return new Promise<Response>((_, reject) => aborted(reject))
        }

        return Promise.resolve(new Response(new ReadableStream({ start: (c) => aborted((e) => c.error(e)) }), { status }))
      })
    )
  }

  it.each(['headers', 'body'] as const)('gives up after 20 s without the %s', async (where) => {
    hang(where)
    let outcome: unknown = 'pending'
    void api.session(7).catch((e: unknown) => (outcome = e))
    await vi.advanceTimersByTimeAsync(19_999)
    expect(outcome).toBe('pending')
    await vi.advanceTimersByTimeAsync(1)
    expect(outcome).toMatchObject({ status: 0, message: 'The server did not answer in time.' })
  })

  it.each([
    ['create', () => api.createMachine('x')],
    ['replace', () => api.replaceKey(2)]
  ])('warns that a timed-out request to %s a key may have worked', async (_, request) => {
    hang('headers')
    const outcome = request().catch((e: unknown) => (e as Error).message)
    await vi.advanceTimersByTimeAsync(20_000)
    expect(await outcome).toContain('The key may still have been created')
  })

  it.each([
    ['create', () => api.createMachine('x')],
    ['replace', () => api.replaceKey(2)]
  ])('warns that a dropped request to %s a key may have worked', async (_, request) => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('failed'))))
    await expect(request()).rejects.toMatchObject({ status: 0, message: expect.stringContaining('may still have been created') as string })
  })

  it('warns that a request to create a token may have worked without an answer', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('failed'))))
    await expect(api.createToken('x')).rejects.toMatchObject({
      status: 0,
      message: expect.stringContaining('The token may still have been created') as string
    })
    await expect(api.revokeToken(1)).rejects.toMatchObject({ message: 'Cannot reach the server.' })
  })

  it('says when the server cannot be reached', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('failed'))))
    await expect(api.me()).rejects.toMatchObject({ status: 0, message: 'Cannot reach the server.' })
  })
})
