import { describe, expect, it } from 'vitest'

import { session } from '../test/fixtures'
import { describeStatus } from './status'

const at = (t: string): number => Date.parse(`2026-12-29T${t}Z`)

describe('describeStatus', () => {
  it('shows a live working session with its tool', () => {
    expect(describeStatus(session(), at('12:00:00'))).toMatchObject({ kind: 'working', label: 'Working', detail: 'running Bash, 2 min' })
  })

  it('says how long a working session has been silent, from 15 minutes on', () => {
    const s = session({ last_activity_at: '2026-12-29T11:59:00Z' })
    expect(describeStatus(s, at('12:13:00'))).toMatchObject({ kind: 'working', detail: 'running Bash, 15 min' })
    expect(describeStatus(s, at('12:14:00'))).toMatchObject({ kind: 'working', detail: 'running Bash, 16 min, last heard 15 min ago' })
  })

  it.each([
    [{ tool: null, background_tasks: 1 }, '1 background task, last heard 31 min ago'],
    [{ tool: null }, '1 sub-agent, last heard 31 min ago'],
    [{ tool: null, subagents: [] }, 'last heard 31 min ago']
  ])('names what a silent session runs: %o', (over, detail) => {
    const s = session({ last_activity_at: '2026-12-29T11:29:00Z', ...over })
    expect(describeStatus(s, at('12:00:00')).detail).toBe(detail)
  })

  it('shows "no signal" only when the server says so, without naming tools', () => {
    const s = session({ state: 'quiet', unconfirmed: true, last_activity_at: '2026-12-29T09:30:00Z', background_tasks: 2 })
    expect(describeStatus(s, at('12:00:00'))).toMatchObject({ kind: 'nosignal', label: 'No signal', detail: 'for 2 h 30 min' })
  })

  it('shows a finished idle session as such', () => {
    const s = session({ state: 'idle', finished: true, tool: null })
    expect(describeStatus(s, at('12:02:00'))).toMatchObject({ kind: 'finished', label: 'Finished', detail: 'for 3 min' })
  })

  it.each([
    ['waiting', 'Waiting for you', 'for 3 min'],
    ['idle', 'Idle', 'for 3 min'],
    ['quiet', 'Quiet', 'for 3 min']
  ] as const)('%s', (state, label, detail) => {
    expect(describeStatus(session({ state, tool: null }), at('12:02:00'))).toMatchObject({ label, detail })
  })

  it('counts waiting from when it began, whatever happens meanwhile', () => {
    const s = session({ state: 'waiting', tool: null, state_since: '2026-12-29T11:40:00Z', last_activity_at: '2026-12-29T11:59:30Z' })
    expect(describeStatus(s, at('12:00:00')).detail).toBe('for 20 min')
  })

  it('says when an ended session ended', () => {
    const s = session({ state: 'ended', tool: null, ended_at: '2026-12-29T11:00:00Z' })
    expect(describeStatus(s, at('12:00:00'))).toMatchObject({ label: 'Ended', detail: '1 h ago' })
  })
})
