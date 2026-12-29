import { beforeEach, describe, expect, it, vi } from 'vitest'

import snapshot from '../../../internal/contract/testdata/ws_snapshot.json'
import type { WSMessage } from '../api/types'
import { session } from '../test/fixtures'
import { FakeSocket } from '../test/socket'
import { connectLive, serverNow, useFleet } from './fleet'
import { useAuth } from './session'

const at = '2026-12-29T12:00:00Z'
const snap = (...ids: number[]): WSMessage => ({ type: 'snapshot', server_time: at, sessions: ids.map((id) => session({ id })) })
const shown = (): number[] => Object.keys(useFleet.getState().sessions).map(Number)
const apply = (m: WSMessage, received = Date.parse(at)): void => useFleet.getState().apply(m, received)

beforeEach(() => {
  useFleet.getState().reset()
  FakeSocket.all = []
})

describe('fleet store', () => {
  it('takes the shared snapshot', () => {
    apply(snapshot as WSMessage)
    expect(useFleet.getState().loaded).toBe(true)
    expect(shown()).toEqual([7])
  })

  it('replaces everything on a snapshot', () => {
    apply(snap(1, 2))
    apply(snap(2, 3))
    expect(shown()).toEqual([2, 3])
  })

  it('updates, adds and removes sessions', () => {
    apply(snap(1))
    apply({ type: 'session', server_time: at, session: session({ id: 2 }) })
    apply({ type: 'session', server_time: at, session: session({ id: 1, goal: 'New goal' }) })
    expect(useFleet.getState().sessions[1]?.goal).toBe('New goal')
    apply({ type: 'session_removed', id: 2 })
    expect(shown()).toEqual([1])
  })

  it('drops a session that ends', () => {
    apply(snap(1, 2))
    apply({ type: 'session', server_time: at, session: session({ id: 1, state: 'ended' }) })
    expect(shown()).toEqual([2])
  })

  it('corrects for the clock of the browser', () => {
    apply(snap(1), Date.parse(at) - 3600_000)
    vi.useFakeTimers()
    vi.setSystemTime(Date.parse(at) - 3600_000 + 5000)
    expect(serverNow()).toBe(Date.parse(at) + 5000)
  })

  it('is not set back by a message that waited out a sleep', () => {
    apply(snap(1), Date.parse(at))
    apply({ type: 'ping', server_time: '2026-12-29T12:00:25Z' }, Date.parse(at) + 3 * 3600_000)
    apply({ type: 'session', server_time: '2026-12-29T12:00:30Z', session: session({ id: 2 }) }, Date.parse(at) + 3 * 3600_000)
    expect(useFleet.getState().offset).toBe(0)

    // A new snapshot is fresh, and replaces the estimate.
    apply(snap(1), Date.parse(at) + 60_000)
    expect(useFleet.getState().offset).toBe(-60_000)
  })

  it('counts machine changes', () => {
    apply({ type: 'machines_changed' })
    apply({ type: 'machines_changed' })
    expect(useFleet.getState().machinesVersion).toBe(2)
  })
})

describe('live connection', () => {
  it('drops sessions that ended while the tab slept', () => {
    vi.useFakeTimers()
    const stop = connectLive((url) => new FakeSocket(url))
    FakeSocket.last.send(snap(1, 2))

    vi.setSystemTime(Date.now() + 4 * 3600_000)
    vi.advanceTimersByTime(10_000)
    expect(FakeSocket.all).toHaveLength(2)
    FakeSocket.last.send(snap(2))

    expect(shown()).toEqual([2])
    expect(useFleet.getState().status).toBe('live')
    stop()
  })

  it('signs out when the server refuses the session', async () => {
    useAuth.setState({ status: 'in' })
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"detail":"sign in first"}', { status: 401 })))
    const stop = connectLive((url) => new FakeSocket(url))
    FakeSocket.last.drop()
    await vi.waitFor(() => expect(useAuth.getState().status).toBe('out'))
    stop()
  })
})
