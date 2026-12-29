import { describe, expect, it } from 'vitest'

import { session } from '../test/fixtures'
import { describeStatus } from './status'

const at = (t: string): number => Date.parse(`2026-12-29T${t}Z`)

describe('describeStatus', () => {
  it('shows a live working session with its tool', () => {
    expect(describeStatus(session(), at('12:00:00'))).toMatchObject({ kind: 'working', label: 'Working', detail: 'running Bash, 2 min' })
  })

  it('turns into "no signal" from the time of the last event, without a message', () => {
    const s = session({ last_activity_at: '2026-12-29T11:59:00Z' })
    expect(describeStatus(s, at('12:13:00')).kind).toBe('working')
    expect(describeStatus(s, at('12:21:00'))).toMatchObject({ kind: 'nosignal', label: 'No signal', detail: 'for 22 min, running Bash' })
    expect(describeStatus(s, at('12:22:00')).detail).toBe('for 23 min, running Bash')
  })

  it('trusts the server flag and names background tasks', () => {
    const s = session({ unconfirmed: true, tool: null, background_tasks: 2, subagents: [] })
    expect(describeStatus(s, at('12:20:00')).detail).toBe('for 21 min, 2 background tasks')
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
