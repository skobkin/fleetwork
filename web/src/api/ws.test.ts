import { beforeEach, describe, expect, it, vi } from 'vitest'

import { FakeSocket } from '../test/socket'
import { backoff, LiveSocket, watchWake, type ConnectionStatus } from './ws'

const snapshot = { type: 'snapshot', server_time: '2026-12-29T12:00:00Z', sessions: [] }

function setup(random = 0.5) {
  const statuses: ConnectionStatus[] = []
  const onMessage = vi.fn()
  const onLost = vi.fn()
  const live = new LiveSocket({
    url: 'ws://fleet.test/api/v1/ws',
    onMessage,
    onStatus: (s) => statuses.push(s),
    onLost,
    createSocket: (url) => new FakeSocket(url),
    random: () => random
  })
  live.start()

  return { live, statuses, onMessage, onLost }
}

function hide(hidden: boolean): void {
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(hidden ? 'hidden' : 'visible')
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  FakeSocket.all = []
  vi.useFakeTimers()
})

describe('backoff', () => {
  it('doubles from 1 s to 30 s', () => {
    expect([0, 1, 2, 3, 4, 5, 20].map((n) => backoff(n, () => 0.5))).toEqual([1000, 2000, 4000, 8000, 16000, 30000, 30000])
  })

  it('has jitter within those bounds', () => {
    expect([backoff(2, () => 0), backoff(2, () => 0.999)]).toEqual([3000, 4998])
    expect([backoff(0, () => 0), backoff(10, () => 1)]).toEqual([1000, 30000])
  })
})

describe('LiveSocket', () => {
  it('passes messages on and is live after the first one', () => {
    const { statuses, onMessage } = setup()
    FakeSocket.last.send(snapshot)
    expect(onMessage).toHaveBeenCalledWith(snapshot)
    expect(statuses).toEqual(['connecting', 'live'])
  })

  it('reconnects with growing delays, which a snapshot resets', () => {
    const { statuses, onLost } = setup()
    for (const delay of [1000, 2000, 4000]) {
      const count = FakeSocket.all.length
      FakeSocket.last.drop()
      vi.advanceTimersByTime(delay - 1)
      expect(FakeSocket.all).toHaveLength(count)
      vi.advanceTimersByTime(1)
      expect(FakeSocket.all).toHaveLength(count + 1)
    }
    expect(onLost).toHaveBeenCalledTimes(3)
    expect(statuses).toContain('offline')

    FakeSocket.last.send(snapshot)
    FakeSocket.last.drop()
    vi.advanceTimersByTime(1000)
    expect(FakeSocket.all).toHaveLength(5)
  })

  it('stays closed once stopped', () => {
    const { live } = setup()
    FakeSocket.last.drop()
    live.stop()
    vi.advanceTimersByTime(60_000)
    expect(FakeSocket.all).toHaveLength(1)
    expect(FakeSocket.last.closed).toBe(true)
  })

  it('ignores a socket it has replaced', () => {
    const { live, onMessage } = setup()
    const old = FakeSocket.last
    live.reconnect()
    old.send(snapshot)
    old.drop()
    vi.advanceTimersByTime(60_000)
    expect(onMessage).not.toHaveBeenCalled()
    expect(FakeSocket.all).toHaveLength(2)
  })
})

describe('a connection that dies without closing', () => {
  const ping = { type: 'ping', server_time: '2026-12-29T12:00:25Z' }

  it('is replaced after 70 s without any message', () => {
    const { statuses, onLost } = setup()
    const first = FakeSocket.last
    first.send(snapshot)
    vi.advanceTimersByTime(69_999)
    expect(statuses.at(-1)).toBe('live')
    vi.advanceTimersByTime(1)
    expect(statuses.at(-1)).toBe('offline')
    expect(first.closed).toBe(true)
    expect(onLost).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(1000)
    expect(FakeSocket.all).toHaveLength(2)
  })

  it('stays while pings arrive', () => {
    const { statuses } = setup()
    FakeSocket.last.send(snapshot)
    for (let i = 0; i < 10; i++) {
      vi.advanceTimersByTime(25_000)
      FakeSocket.last.send(ping)
    }
    expect(FakeSocket.all).toHaveLength(1)
    expect(statuses.at(-1)).toBe('live')
  })

  it('is given up too when it never sends anything', () => {
    setup()
    vi.advanceTimersByTime(71_000)
    expect(FakeSocket.all).toHaveLength(2)
  })
})

describe('watchWake', () => {
  it('reconnects when the tab is shown after a while, even if the socket looks open', () => {
    const { live } = setup()
    FakeSocket.last.send(snapshot)
    const stop = watchWake(live)

    hide(true)
    vi.advanceTimersByTime(5000)
    hide(false)
    expect(FakeSocket.all).toHaveLength(1)

    hide(true)
    vi.advanceTimersByTime(60_000)
    hide(false)
    expect(FakeSocket.all).toHaveLength(2)
    stop()
  })

  it('reconnects at once when shown while offline', () => {
    const { live } = setup()
    const stop = watchWake(live)
    FakeSocket.last.drop()
    hide(false)
    expect(FakeSocket.all).toHaveLength(2)
    stop()
  })

  it('notices that the computer slept without any event', () => {
    const { live } = setup()
    FakeSocket.last.send(snapshot)
    const stop = watchWake(live)
    vi.advanceTimersByTime(60_000)
    expect(FakeSocket.all).toHaveLength(1)

    vi.setSystemTime(Date.now() + 3 * 3600_000)
    vi.advanceTimersByTime(10_000)
    expect(FakeSocket.all).toHaveLength(2)
    stop()
  })

  it('reconnects when the network returns', () => {
    const { live } = setup()
    const stop = watchWake(live)
    window.dispatchEvent(new Event('online'))
    expect(FakeSocket.all).toHaveLength(2)
    stop()
  })
})
